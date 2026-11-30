package kubeadm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadyLocalAPIKeepsKubeadmEndpoint(t *testing.T) {
	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	}))
	defer local.Close()

	pending, err := pendingKMSReadiness(local.URL+"/readyz", "https://discovery.invalid")
	if err != nil || pending != nil {
		t.Fatalf("ready local API: pending = %v, err = %v", pending != nil, err)
	}
}

func TestKMSJoinReadiness(t *testing.T) {
	const kms = "[-]kms-provider-0 failed: reason withheld\n"
	const informer = "[-]informer-sync failed: reason withheld\n"
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		pending bool
		wantErr bool
	}{
		{"local API recovered", 200, "ok", false, false},
		{"indexed KMS provider", 500, kms, true, false},
		{"KMS blocks informer sync", 500, "[+]etcd ok\n" + informer + kms, true, false},
		{"aggregate KMS provider", 500, "[-]kms-providers failed: reason withheld", true, false},
		{"KMS with unrelated failure", 500, kms + "[-]etcd failed: reason withheld", false, true},
		{"unrelated failure", 500, informer, false, true},
		{"KMS passing", 500, "[+]kms-provider-0 ok\n" + informer, false, true},
		{"unknown KMS check", 500, "[-]kms-provider-unknown failed: reason withheld", false, true},
		{"malformed response", 500, kms + "[-]etcd", false, true},
		{"unauthorized", 401, kms, false, true},
		{"forbidden", 403, kms, false, true},
		{"proxy failure", 503, kms, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var discoveryChecked atomic.Bool
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/local/readyz":
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
				case "/discovery/readyz":
					discoveryChecked.Store(true)
					fmt.Fprintln(w, "ok")
				default:
					http.NotFound(w, r)
				}
			}))
			defer api.Close()
			r := &joinReadiness{client: api.Client()}
			pending, err := r.checkKMS(api.URL+"/local/readyz", api.URL+"/discovery", 5*time.Millisecond, 100*time.Millisecond)
			if (err != nil) != tc.wantErr || (pending != nil) != tc.pending || discoveryChecked.Load() != tc.pending {
				t.Fatalf("pending = %v, discovery checked = %v, err = %v", pending != nil, discoveryChecked.Load(), err)
			}
		})
	}
}

func TestKMSJoinRequiresVerifiedTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "[-]kms-provider-0 failed: reason withheld", 500)
	}))
	defer server.Close()
	r := &joinReadiness{client: &http.Client{Timeout: time.Second}}
	pending, err := r.checkKMS(server.URL+"/readyz", "https://discovery.invalid", time.Second, 500*time.Millisecond)
	if pending != nil || err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("untrusted API: pending = %v, err = %v", pending != nil, err)
	}
}

func TestLocalReadinessTimeoutStopsJoin(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 50 * time.Millisecond
	r := &joinReadiness{client: client}
	pending, err := r.checkKMS(server.URL+"/readyz", "https://discovery.invalid", 5*time.Millisecond, 110*time.Millisecond)
	if pending != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed out local API: pending = %v, err = %v", pending != nil, err)
	}
}

func TestKMSJoinWaitsForFullReadiness(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/readyz" {
			t.Errorf("request used %q", r.URL.RequestURI())
		}
		http.Error(w, "[-]kms-provider-0 failed: reason withheld", 500)
	}))
	defer server.Close()
	r := &joinReadiness{client: server.Client()}
	err := r.wait(server.URL+"/readyz", 50*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected readiness deadline, got %v", err)
	}
}

func TestKMSJoinWaitsForStorageStartup(t *testing.T) {
	var local, discovery atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/discovery/readyz" {
			discovery.Add(1)
			if local.Load() < 2 {
				t.Error("checked discovery while storage-readiness was failing")
			}
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintln(w, "[-]kms-provider-0 failed: reason withheld")
		fmt.Fprintln(w, "[-]informer-sync failed: reason withheld")
		if local.Add(1) == 1 {
			fmt.Fprintln(w, "[-]poststarthook/storage-readiness failed: reason withheld")
		}
	}))
	defer server.Close()
	r := &joinReadiness{client: server.Client()}
	pending, err := r.checkKMS(server.URL+"/local/readyz", server.URL+"/discovery", 5*time.Millisecond, time.Second)
	if err != nil || pending != r || discovery.Load() != 1 {
		t.Fatalf("pending=%t discovery probes=%d err=%v", pending != nil, discovery.Load(), err)
	}
}

func TestKMSBootstrapRestoresKubeletEndpoint(t *testing.T) {
	startErr, restoreErr := errors.New("starting kubelet"), errors.New("restoring kubelet endpoint")
	for _, tc := range []struct {
		name    string
		start   error
		restore error
		probes  int32
	}{
		{"success checks readiness again after restore", nil, nil, 2},
		{"failed startup restores endpoint", startErr, nil, 0},
		{"failed startup and restore reports both errors", startErr, restoreErr, 0},
		{"failed restore stops join", nil, restoreErr, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var restored atomic.Bool
			var probes atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.RequestURI() != "/readyz" || restored.Load() != (probes.Add(1) == 2) {
					t.Error("unexpected readiness check or endpoint restoration order")
				}
			}))
			defer server.Close()
			r := &joinReadiness{client: server.Client()}
			err := r.bootstrapKubelet(server.URL+"/readyz", time.Second, func() error { return tc.start }, func() error {
				restored.Store(true)
				return tc.restore
			})
			if !restored.Load() || probes.Load() != tc.probes || (err == nil) != (tc.start == nil && tc.restore == nil) ||
				(tc.start != nil && !errors.Is(err, tc.start)) || (tc.restore != nil && !errors.Is(err, tc.restore)) {
				t.Fatalf("restored=%t probes=%d err=%v", restored.Load(), probes.Load(), err)
			}
		})
	}
}

func TestKMSBootstrapRestoresEndpointIfProviderNeverStarts(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Error(w, "[-]kms-provider-0 failed: reason withheld", http.StatusInternalServerError)
	}))
	defer server.Close()
	r := &joinReadiness{client: server.Client()}
	restored := false
	err := r.bootstrapKubelet(server.URL+"/readyz", 100*time.Millisecond, func() error { return nil }, func() error {
		restored = true
		return nil
	})
	if !restored || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("restored=%t err=%v", restored, err)
	}
}
