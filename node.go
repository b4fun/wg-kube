package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// DiscoverExternalIP reads the node object and returns the first ExternalIP found.
// Falls back to InternalIP if no ExternalIP is available.
func DiscoverExternalIP(ctx context.Context, clientset kubernetes.Interface, nodeName string) (string, error) {
	node, err := clientset.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("failed to get node %s: %w", nodeName, err)
	}

	var externalIP, internalIP string
	for _, addr := range node.Status.Addresses {
		switch addr.Type {
		case corev1.NodeExternalIP:
			externalIP = addr.Address
		case corev1.NodeInternalIP:
			internalIP = addr.Address
		}
	}

	if externalIP != "" {
		return externalIP, nil
	}
	if internalIP != "" {
		log.Printf("WARNING: no ExternalIP found for node %s, falling back to InternalIP %s", nodeName, internalIP)
		return internalIP, nil
	}

	return "", fmt.Errorf("no ExternalIP or InternalIP found for node %s", nodeName)
}

// AnnotateNode patches the given node with the provided annotations.
func AnnotateNode(ctx context.Context, clientset kubernetes.Interface, nodeName string, annotations map[string]string) error {
	// Build a JSON merge patch for metadata.annotations
	patch := map[string]interface{}{
		"metadata": map[string]interface{}{
			"annotations": annotations,
		},
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal annotation patch: %w", err)
	}

	_, err = clientset.CoreV1().Nodes().Patch(ctx, nodeName, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("failed to patch node %s annotations: %w", nodeName, err)
	}

	log.Printf("Annotated node %s with %v", nodeName, annotations)
	return nil
}

// LabelNode patches the given node with the provided labels.
func LabelNode(ctx context.Context, clientset kubernetes.Interface, nodeName string, labels map[string]string) error {
	patch := map[string]interface{}{
		"metadata": map[string]interface{}{
			"labels": labels,
		},
	}

	patchBytes, err := json.Marshal(patch)
	if err != nil {
		return fmt.Errorf("failed to marshal label patch: %w", err)
	}

	_, err = clientset.CoreV1().Nodes().Patch(ctx, nodeName, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("failed to patch node %s labels: %w", nodeName, err)
	}

	log.Printf("Labeled node %s with %v", nodeName, labels)
	return nil
}
