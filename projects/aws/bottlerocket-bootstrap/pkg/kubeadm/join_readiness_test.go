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
			pending, err := r.checkKMS(api.URL+"/local/readyz", api.URL+"/discovery")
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
	pending, err := r.checkKMS(server.URL+"/readyz", "https://discovery.invalid")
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
	pending, err := r.checkKMS(server.URL+"/readyz", "https://discovery.invalid")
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
