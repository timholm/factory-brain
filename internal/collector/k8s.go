package collector

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// K8sCollector gathers Kubernetes pod health data via kubectl.
type K8sCollector struct {
	namespace string
}

// NewK8sCollector creates a collector for the given namespace.
func NewK8sCollector(namespace string) *K8sCollector {
	return &K8sCollector{namespace: namespace}
}

// GetPods returns the status of all pods in the factory namespace.
func (k *K8sCollector) GetPods() ([]PodStatus, error) {
	out, err := exec.Command("kubectl", "get", "pods",
		"-n", k.namespace,
		"-o", "custom-columns=NAME:.metadata.name,STATUS:.status.phase,READY:.status.containerStatuses[0].ready,RESTARTS:.status.containerStatuses[0].restartCount,AGE:.metadata.creationTimestamp",
		"--no-headers",
	).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("kubectl get pods: %w: %s", err, string(out))
	}

	return parsePodOutput(string(out))
}

// parsePodOutput parses the custom-columns output from kubectl.
func parsePodOutput(raw string) ([]PodStatus, error) {
	var pods []PodStatus
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		restarts, _ := strconv.Atoi(fields[3])
		pods = append(pods, PodStatus{
			Name:     fields[0],
			Status:   fields[1],
			Ready:    fields[2],
			Restarts: restarts,
			Age:      fields[4],
		})
	}
	return pods, nil
}

// RestartPod deletes a pod to trigger a restart.
func (k *K8sCollector) RestartPod(name string) error {
	out, err := exec.Command("kubectl", "delete", "pod", name,
		"-n", k.namespace,
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("kubectl delete pod %s: %w: %s", name, err, string(out))
	}
	return nil
}

// ScaleDeployment sets the replica count for a deployment.
func (k *K8sCollector) ScaleDeployment(name string, replicas int) error {
	out, err := exec.Command("kubectl", "scale", "deployment", name,
		"-n", k.namespace,
		"--replicas", strconv.Itoa(replicas),
	).CombinedOutput()
	if err != nil {
		return fmt.Errorf("kubectl scale %s: %w: %s", name, err, string(out))
	}
	return nil
}

// GetLogs returns the last N lines of logs for a pod.
func (k *K8sCollector) GetLogs(podName string, lines int) (string, error) {
	out, err := exec.Command("kubectl", "logs", podName,
		"-n", k.namespace,
		"--tail", strconv.Itoa(lines),
	).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("kubectl logs %s: %w: %s", podName, err, string(out))
	}
	return string(out), nil
}
