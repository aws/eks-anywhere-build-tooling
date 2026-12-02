package kubeadm

import (
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/pkg/errors"
	versionutil "k8s.io/apimachinery/pkg/util/version"

	"github.com/aws/eks-anywhere-build-tooling/bottlerocket-bootstrap/pkg/utils"
)

func controlPlaneJoin() error {
	err := setHostName(kubeadmJoinFile)
	if err != nil {
		return errors.Wrap(err, "Error replacing hostname on kubeadm")
	}

	// start optional EBS initialization
	ebsInitControl := startEbsInit()

	cmd := exec.Command(kubeadmBinary, utils.LogVerbosity, "join", "phase", "control-plane-prepare", "all", "--config", kubeadmJoinFile)
	if err := cmd.Run(); err != nil {
		return errors.Wrapf(err, "Error running command: %v", cmd)
	}

	cmd = exec.Command(kubeadmBinary, utils.LogVerbosity, "join", "phase", "kubelet-start", "--config", kubeadmJoinFile)
	if err := cmd.Start(); err != nil {
		return errors.Wrapf(err, "Error running command: %v", cmd)
	}

	err = killCmdAfterJoinFilesGeneration(cmd)
	if err != nil {
		return errors.Wrap(err, "Error waiting for worker join files")
	}

	kubeletAPIServer, err := utils.GetApiServerFromKubeConfig(bootstrapKubeletConfigPath)
	if err != nil {
		return errors.Wrap(err, "Error getting kubelet api server")
	}

	dns, err := getDNSFromJoinConfig(kubeletConfigFile)
	if err != nil {
		return errors.Wrap(err, "Error getting api server")
	}

	discoveryAPIServer, token, err := getBootstrapFromJoinConfig(kubeadmJoinFile)
	if err != nil {
		return errors.Wrap(err, "Error getting api server")
	}

	// Get CA
	b64CA, err := getEncodedCA()
	if err != nil {
		return errors.Wrap(err, "Error reading the ca data")
	}

	kubeadmVersion, err := getKubeadmVersion()
	if err != nil {
		return errors.Wrapf(err, "getting kubeadm version")
	}

	isEtcdExternal, err := isClusterWithExternalEtcd(kubeconfigPath)
	if err != nil {
		return err
	}

	var kubeadmEtcdJoinCmd *exec.Cmd
	if !isEtcdExternal {
		kubeadmEtcdJoinCmd, err = joinLocalEtcd(kubeadmVersion)
		if err != nil {
			return err
		}
	}

	// Start the control plane while kubelet is still in standalone mode.
	podDefinitions, err := utils.EnableStaticPods(staticPodManifestsPath)
	if err != nil {
		return errors.Wrap(err, "Error enabling static pods")
	}

	err = utils.WaitForPods(podDefinitions)
	if err != nil {
		return errors.Wrapf(err, "Error waiting for static pods to be up")
	}

	localApiServerReadinessEndpoint, err := getLocalApiServerReadinessEndpoint()
	if err != nil {
		fmt.Printf("unable to get local apiserver readiness endpoint, falling back to localhost:6443. caused by: %s", err.Error())
		localApiServerReadinessEndpoint = "https://localhost:6443/readyz"
	}

	initialAPIServer := kubeletAPIServer
	kmsReadiness, err := pendingKMSReadiness(localApiServerReadinessEndpoint, discoveryAPIServer)
	if err != nil {
		return err
	}
	if kmsReadiness != nil {
		// A node-local KMS provider can depend on a DaemonSet and a projected
		// service account token. Register through a ready API so kubelet can run it.
		fmt.Println("Local KMS provider is pending; using the ready discovery API for kubelet registration")
		initialAPIServer = discoveryAPIServer
	}

	args := []string{
		"set",
		"kubernetes.api-server=" + initialAPIServer,
		"kubernetes.cluster-certificate=" + b64CA,
		"kubernetes.cluster-dns-ip=" + dns,
		"kubernetes.bootstrap-token=" + token,
		"kubernetes.authentication-mode=tls",
		"kubernetes.standalone-mode=false",
	}

	kubeletTlsConfig := readKubeletTlsConfig(&RealFileReader{})
	if kubeletTlsConfig != nil {
		args = append(args, "settings.kubernetes.server-certificate="+kubeletTlsConfig.KubeletServingCert)
		args = append(args, "settings.kubernetes.server-key="+kubeletTlsConfig.KubeletServingPrivateKey)
	}

	startKubelet := func() error {
		if err := exec.Command(utils.ApiclientBinary, args...).Run(); err != nil {
			return errors.Wrap(err, "configuring kubelet for TLS bootstrap")
		}
		return waitForActiveKubelet()
	}

	if kmsReadiness == nil {
		err = startKubelet()
	} else {
		var restoreEndpoint func() error
		if initialAPIServer != kubeletAPIServer {
			restoreEndpoint = func() error {
				fmt.Println("Restoring the kubeadm-selected kubelet endpoint")
				if err := exec.Command(utils.ApiclientBinary, "set", "kubernetes.api-server="+kubeletAPIServer).Run(); err != nil {
					return err
				}
				return waitForActiveKubelet()
			}
		}
		err = kmsReadiness.bootstrapKubelet(localApiServerReadinessEndpoint, 5*time.Minute, startKubelet, restoreEndpoint)
	}
	if err != nil {
		return err
	}

	err = utils.WaitFor200(discoveryAPIServer+"/healthz", 30*time.Second)
	if err != nil {
		return err
	}

	cmd = exec.Command(kubeadmBinary, utils.LogVerbosity, "join", "--skip-phases", controlPlaneJoinSkipPhases(kubeadmVersion),
		"--config", kubeadmJoinFile)
	if err := cmd.Run(); err != nil {
		return errors.Wrapf(err, "Error running command: %v", cmd)
	}

	if ebsInitControl != nil {
		checkEbsInit(ebsInitControl)
	}

	// For Kubernetes >= v1.33, we no longer kill the kubeadm process inside joinLocalEtcd.
	// Therefore, we explicitly wait for kubeadm to complete here
	// to ensure the control plane join phase (including etcd promotion) finishes successfully.
	if kubeadmEtcdJoinCmd != nil {
		fmt.Println("⏳ Waiting for kubeadm to finish...")
		if err := kubeadmEtcdJoinCmd.Wait(); err != nil {
			return errors.Wrapf(err, "command failed: %v", kubeadmEtcdJoinCmd)
		}
	}

	fmt.Println("Control plane join completed")
	return nil
}

func controlPlaneJoinSkipPhases(version *versionutil.Version) string {
	const completed = "preflight,control-plane-prepare,kubelet-start,"
	// In v1.35 ControlPlaneKubeletLocalMode became GA and the stacked etcd
	// join uses the top-level phase exclusively.
	if version.AtLeast(versionutil.MajorMinor(1, 35)) {
		return completed + "etcd-join,kubelet-wait-bootstrap"
	}
	if version.AtLeast(versionutil.MajorMinor(1, 31)) {
		return completed + "control-plane-join/etcd,kubelet-wait-bootstrap"
	}
	return completed + "control-plane-join/etcd"
}

func joinLocalEtcd(version *versionutil.Version) (*exec.Cmd, error) {
	k8s131Compare, err := version.Compare("1.31.0")
	if err != nil {
		return nil, errors.Wrap(err, "Error comparing kubeadm version with v1.31.0")
	}

	var cmd *exec.Cmd
	joinCmdArgs := []string{utils.LogVerbosity, "join", "phase", "control-plane-join", "etcd", "--config", kubeadmJoinFile}
	// From K8s 1.31, the 'ControlPlaneKubeletLocalMode' feature gate is set to true by default.
	// Reference: https://github.com/kubernetes/kubernetes/pull/125582
	// Ideally we would want to run just the 'control-plane-join-etcd' phase introduced from above PR,
	// but kubeadm throws an error when we pass config file to the above phase, without the config
	// command hangs as it unable to find the required cluster-info
	// instead skip all the other phases in join so that only 'control-plane-join-etcd' phase runs
	if k8s131Compare != -1 {
		joinCmdArgs = []string{utils.LogVerbosity, "join", "--skip-phases", "preflight,control-plane-prepare,kubelet-start,control-plane-join,kubelet-wait-bootstrap,wait-control-plane", "--config", kubeadmJoinFile}
	}

	cmd = exec.Command(kubeadmBinary, joinCmdArgs...)
	cmd.Stdout = os.Stdout
	if err := cmd.Start(); err != nil {
		return nil, errors.Wrapf(err, "Error running command: %v", cmd)
	}

	k8s133Compare, err := version.Compare("1.33.0")
	if err != nil {
		return nil, errors.Wrap(err, "error comparing kubeadm version with v1.33.0")
	}

	// Kill kubeadm for versions < v1.33.0.
	// In v1.33.0 and above, kubeadm includes logic to promote the etcd learner to a voting member
	// after the static pod is up, so we must allow kubeadm to continue running.
	// Killing it early would prevent learner promotion and result in an incomplete etcd join.
	shouldKill := k8s133Compare == -1

	// Get kubeadm to write out the manifest for etcd.
	// It will wait for etcd to start, which won't succeed because we need to set the static-pods in the BR api.
	etcdCheckFiles := []string{"/etc/kubernetes/manifests/etcd.yaml"}
	if err := utils.WaitForManifestAndOptionallyKillCmd(cmd, etcdCheckFiles, shouldKill); err != nil {
		return nil, errors.Wrap(err, "Error waiting for etcd manifest files")
	}

	if shouldKill {
		// Kubeadm was explicitly stopped earlier (for < v1.33), so nothing to wait for.
		return nil, nil
	}

	// For >= v1.33, we let kubeadm run to allow etcd learner promotion.
	// Returning the kubeadm command handle to wait for its completion before the bootstrap container exits.
	return cmd, nil
}
