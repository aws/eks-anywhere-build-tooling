package kubeadm

import (
	"testing"

	versionutil "k8s.io/apimachinery/pkg/util/version"
)

func TestControlPlaneJoinSkipPhases(t *testing.T) {
	const completed = "preflight,control-plane-prepare,kubelet-start,"
	tests := []struct {
		version string
		want    string
	}{
		{"v1.30.14", completed + "control-plane-join/etcd"},
		{"v1.31.14-eks-bca9cf6", completed + "control-plane-join/etcd,kubelet-wait-bootstrap"},
		{"v1.34.0", completed + "control-plane-join/etcd,kubelet-wait-bootstrap"},
		{"v1.35.0", completed + "etcd-join,kubelet-wait-bootstrap"},
		{"v1.36.5-eks-577a51e", completed + "etcd-join,kubelet-wait-bootstrap"},
	}
	for _, test := range tests {
		t.Run(test.version, func(t *testing.T) {
			if got := controlPlaneJoinSkipPhases(versionutil.MustParseGeneric(test.version)); got != test.want {
				t.Errorf("controlPlaneJoinSkipPhases() = %q, want %q", got, test.want)
			}
		})
	}
}
