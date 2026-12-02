package kubeadm

import (
	"context"
	"errors"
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
		Timeout:         15 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("creating API readiness client: %w", err)
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r := &joinReadiness{client: client}
	// The storage-readiness post-start hook can take a minute to complete.
	return r.checkKMS(localURL, discoveryAPI, 5*time.Second, 90*time.Second)
}

func (r *joinReadiness) checkKMS(localURL, discoveryAPI string, interval, timeout time.Duration) (*joinReadiness, error) {
	var pending *joinReadiness
	err := pollReadiness(interval, timeout, func(ctx context.Context) error {
		status, body, err := r.get(ctx, localURL)
		if err != nil {
			return fmt.Errorf("checking local API readiness: %w", err)
		}
		if status == http.StatusOK {
			return nil
		}
		if status != http.StatusInternalServerError || !onlyKMSPending(body) {
			return fmt.Errorf("local API readiness probe failed (HTTP %d): %s", status, body)
		}
		if err := r.ready(ctx, discoveryAPI+"/readyz"); err != nil {
			return fmt.Errorf("checking discovery API readiness before kubelet registration: %w", err)
		}
		pending = r
		return nil
	})
	return pending, err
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

func (r *joinReadiness) ready(ctx context.Context, endpoint string) error {
	status, body, err := r.get(ctx, endpoint)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("%s returned HTTP %d: %s", endpoint, status, body)
	}
	return nil
}

func (r *joinReadiness) wait(endpoint string, timeout time.Duration) error {
	return pollReadiness(5*time.Second, timeout, func(ctx context.Context) error {
		return r.ready(ctx, endpoint)
	})
}

func pollReadiness(interval, timeout time.Duration, check func(context.Context) error) error {
	var lastErr error
	err := wait.PollUntilContextTimeout(context.Background(), interval, timeout, true, func(ctx context.Context) (bool, error) {
		err := check(ctx)
		if err == nil {
			return true, nil
		}
		// Keep the last probe response when the polling deadline cancels a request.
		if ctx.Err() == nil || lastErr == nil {
			lastErr = err
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("waiting for API readiness: %w (last probe: %v)", err, lastErr)
	}
	return nil
}

// Restore the kubeadm-selected endpoint even when the initial settings operation
// or the local readiness check fails after the discovery endpoint was applied.
func (r *joinReadiness) bootstrapKubelet(localURL string, localTimeout time.Duration, start, restore func() error) error {
	err := start()
	if err == nil {
		if readyErr := r.wait(localURL, localTimeout); readyErr != nil {
			err = fmt.Errorf("waiting for the local API after kubelet registration: %w", readyErr)
		}
	}
	if restore != nil {
		if restoreErr := restore(); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restoring the kubeadm-selected kubelet endpoint: %w", restoreErr))
		}
		if err == nil {
			return r.wait(localURL, 30*time.Second)
		}
	}
	return err
}
