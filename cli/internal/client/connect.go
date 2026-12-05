package client

import (
	"context"
	"fmt"
	"io"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/portforward"
)

// Service is the Service of the Supervisors that a chart installs, and the
// name of its port of the API.
const (
	Service     = "aviary-supervisor"
	servicePort = "http"
)

// Cluster says how to reach the API in a cluster: through the Service of the
// Supervisors in Namespace, in the cluster of a kubeconfig file and context.
// Empty fields mean the kubeconfig's defaults, as kubectl has them.
type Cluster struct {
	Kubeconfig, Context, Namespace string
}

// Forward forwards a local port to a ready Supervisor of the cluster, as
// kubectl port-forward does, and returns the API's address at that port and
// a function that stops the forwarding. The port is on the loopback
// interface only.
func Forward(ctx context.Context, cluster Cluster) (string, func(), error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = cluster.Kubeconfig
	loaded := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: cluster.Context})
	config, err := loaded.ClientConfig()
	if err != nil {
		return "", nil, fmt.Errorf("read kubeconfig: %w", err)
	}
	namespace := cluster.Namespace
	if namespace == "" {
		namespace = "aviary-system"
	}
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return "", nil, err
	}
	pod, port, err := supervisor(ctx, clientset, namespace)
	if err != nil {
		return "", nil, err
	}
	request := clientset.CoreV1().RESTClient().Post().Resource("pods").Namespace(namespace).Name(pod).SubResource("portforward")
	dialer, err := portforward.NewSPDYOverWebsocketDialer(request.URL(), config)
	if err != nil {
		return "", nil, err
	}
	stop, ready := make(chan struct{}), make(chan struct{})
	forwarder, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, []string{fmt.Sprintf("0:%d", port)}, stop, ready, io.Discard, io.Discard)
	if err != nil {
		return "", nil, err
	}
	failed := make(chan error, 1)
	go func() { failed <- forwarder.ForwardPorts() }()
	select {
	case <-ready:
	case err := <-failed:
		return "", nil, fmt.Errorf("forward a port to the Supervisor %s: %w", pod, err)
	case <-ctx.Done():
		close(stop)
		return "", nil, ctx.Err()
	}
	ports, err := forwarder.GetPorts()
	if err != nil || len(ports) == 0 {
		close(stop)
		return "", nil, fmt.Errorf("forward a port to the Supervisor %s: %w", pod, err)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", ports[0].Local), func() { close(stop) }, nil
}

// supervisor returns a ready pod of the Supervisors' Service and its port of
// the API.
func supervisor(ctx context.Context, clientset kubernetes.Interface, namespace string) (string, int32, error) {
	service, err := clientset.CoreV1().Services(namespace).Get(ctx, Service, metav1.GetOptions{})
	if err != nil {
		return "", 0, fmt.Errorf("find the Supervisors of Aviary in the namespace %s: %w", namespace, err)
	}
	var target string
	for _, port := range service.Spec.Ports {
		if port.Name == servicePort {
			target = port.TargetPort.String()
		}
	}
	pods, err := clientset.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: labels.SelectorFromSet(service.Spec.Selector).String(),
	})
	if err != nil {
		return "", 0, err
	}
	for _, pod := range pods.Items {
		if !ready(pod) {
			continue
		}
		for _, container := range pod.Spec.Containers {
			for _, port := range container.Ports {
				if port.Name == target || fmt.Sprint(port.ContainerPort) == target {
					return pod.Name, port.ContainerPort, nil
				}
			}
		}
	}
	return "", 0, fmt.Errorf("no Supervisor of Aviary is ready in the namespace %s", namespace)
}

func ready(pod corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning || pod.DeletionTimestamp != nil {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// Server returns the API's address that a flag or the environment gives, in
// the form http[s]://host[:port], or "" if neither gives one.
func Server(flag, environment string) (string, error) {
	address := flag
	if address == "" {
		address = environment
	}
	if address == "" {
		return "", nil
	}
	if !strings.HasPrefix(address, "http://") && !strings.HasPrefix(address, "https://") {
		return "", fmt.Errorf("the server %q is not an address that begins with http:// or https://", address)
	}
	return strings.TrimSuffix(address, "/"), nil
}
