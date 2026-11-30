package kubeadm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"

	"github.com/aws/eks-anywhere-build-tooling/bottlerocket-bootstrap/pkg/utils"
)

// kube-apiserver names individual providers kms-provider-N and its aggregate
// health check kms-providers when automatic configuration reload is enabled.
var kmsCheck = regexp.MustCompile(`^kms-provider(-[0-9]+|s)$`)

type joinReadiness struct {
	client *http.Client
}

func pendingKMSReadiness(localURL, discoveryAPI string) (*joinReadiness, error) {
	// Preserve kubeadm's endpoint whenever the existing readiness gate succeeds.
	if err := utils.WaitFor200(localURL, 30*time.Second); err == nil {
		return nil, nil
	}

	u, err := url.Parse(localURL)
	if err != nil || u.Scheme != "https" || u.Path != "/readyz" || u.RawQuery != "" {
		return nil, fmt.Errorf("local API readiness probe %s did not succeed", localURL)
	}
	client, err := rest.HTTPClientFor(&rest.Config{
		TLSClientConfig: rest.TLSClientConfig{CAFile: kubernetesCACertFile},
		Timeout:         5 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("creating API readiness client: %w", err)
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r := &joinReadiness{client: client}
	return r.checkKMS(localURL, discoveryAPI)
}

func (r *joinReadiness) checkKMS(localURL, discoveryAPI string) (*joinReadiness, error) {
	status, body, err := r.get(context.Background(), localURL)
	if err != nil {
		return nil, fmt.Errorf("checking local API readiness: %w", err)
	}
	if status == http.StatusOK {
		return nil, nil
	}
	if status != http.StatusInternalServerError || !onlyKMSPending(body) {
		return nil, fmt.Errorf("local API readiness probe failed (HTTP %d): %s", status, body)
	}
	if err := r.wait(discoveryAPI+"/readyz", 30*time.Second); err != nil {
		return nil, fmt.Errorf("checking discovery API readiness before kubelet registration: %w", err)
	}
	return r, nil
}

func onlyKMSPending(body string) bool {
	var kmsPending bool
	for _, line := range strings.Split(body, "\n") {
		failure, found := strings.CutPrefix(line, "[-]")
		if !found {
			continue
		}
		name, _, found := strings.Cut(failure, " failed:")
		switch {
		case !found:
			return false
		case kmsCheck.MatchString(name):
			kmsPending = true
		case name == "informer-sync":
			// Informers reading encrypted objects cannot sync until KMS is ready.
		default:
			return false
		}
	}
	return kmsPending
}

func (r *joinReadiness) get(ctx context.Context, endpoint string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, "", err
	}
	if req.URL.Scheme != "https" {
		return 0, "", fmt.Errorf("expected an HTTPS readiness endpoint: %s", endpoint)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	const maxBody = 64 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if len(body) > maxBody {
		return 0, "", fmt.Errorf("readiness response exceeded %d bytes", maxBody)
	}
	return resp.StatusCode, strings.TrimSpace(string(body)), err
}

func (r *joinReadiness) wait(endpoint string, timeout time.Duration) error {
	var lastErr error
	err := wait.PollUntilContextTimeout(context.Background(), 5*time.Second, timeout, true, func(ctx context.Context) (bool, error) {
		status, body, err := r.get(ctx, endpoint)
		if err != nil {
			lastErr = err
			return false, nil
		}
		if status != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d: %s", status, body)
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for %s: %w (last response: %v)", endpoint, err, lastErr)
	}
	return nil
}
