package main

import (
	"context"
	"fmt"
	"log"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

const (
	resyncPeriod = 30 * time.Second
)

// ControllerConfig holds the configuration for the WireGuard hub controller.
type ControllerConfig struct {
	AnnotationPrefix string // e.g. "wireguard.kube/"
	InterfaceName    string // e.g. "wg0"
	ListenPort       int    // e.g. 51820
	Address          string // e.g. "100.96.0.1/24"
	NodeName         string // the hub node's name
	PrivateKey       string // base64-encoded private key
	PublicKey        string // base64-encoded public key
}

// Annotation/label key helpers derived from the prefix.
func (c *ControllerConfig) annotationPublicKey() string { return c.AnnotationPrefix + "public-key" }
func (c *ControllerConfig) annotationAllowedIPs() string {
	return c.AnnotationPrefix + "allowed-ips"
}
func (c *ControllerConfig) annotationEndpoint() string { return c.AnnotationPrefix + "endpoint" }
func (c *ControllerConfig) labelPeer() string          { return c.AnnotationPrefix + "peer" }
func (c *ControllerConfig) labelHub() string           { return c.AnnotationPrefix + "hub" }

// Controller watches Kubernetes nodes for WireGuard peer registrations
// and applies peer configuration to the local WireGuard interface.
type Controller struct {
	clientset kubernetes.Interface
	config    ControllerConfig
}

// NewController creates a new WireGuard hub controller.
func NewController(clientset kubernetes.Interface, config ControllerConfig) *Controller {
	return &Controller{
		clientset: clientset,
		config:    config,
	}
}

// Run starts the controller. It sets up a node informer, watches for changes,
// and reconciles the WireGuard interface peers on every relevant event.
// It blocks until the context is cancelled.
func (c *Controller) Run(ctx context.Context) error {
	factory := informers.NewSharedInformerFactory(c.clientset, resyncPeriod)
	nodeInformer := factory.Core().V1().Nodes().Informer()

	_, err := nodeInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			node, ok := obj.(*corev1.Node)
			if !ok {
				return
			}
			if c.isWireGuardPeer(node) {
				log.Printf("Peer node added: %s", node.Name)
				if err := c.reconcile(ctx); err != nil {
					log.Printf("ERROR: reconcile failed on add: %v", err)
				}
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			oldNode, ok1 := oldObj.(*corev1.Node)
			newNode, ok2 := newObj.(*corev1.Node)
			if !ok1 || !ok2 {
				return
			}
			// Reconcile if a node became a peer, stopped being a peer, or annotations changed
			oldIsPeer := c.isWireGuardPeer(oldNode)
			newIsPeer := c.isWireGuardPeer(newNode)
			if oldIsPeer != newIsPeer || (newIsPeer && c.annotationsChanged(oldNode, newNode)) {
				log.Printf("Peer node updated: %s", newNode.Name)
				if err := c.reconcile(ctx); err != nil {
					log.Printf("ERROR: reconcile failed on update: %v", err)
				}
			}
		},
		DeleteFunc: func(obj interface{}) {
			node, ok := obj.(*corev1.Node)
			if !ok {
				tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
				if !ok {
					return
				}
				node, ok = tombstone.Obj.(*corev1.Node)
				if !ok {
					return
				}
			}
			if c.isWireGuardPeer(node) {
				log.Printf("Peer node deleted: %s", node.Name)
				if err := c.reconcile(ctx); err != nil {
					log.Printf("ERROR: reconcile failed on delete: %v", err)
				}
			}
		},
	})
	if err != nil {
		return fmt.Errorf("failed to add event handler: %w", err)
	}

	// Start informer
	factory.Start(ctx.Done())

	// Wait for cache sync
	log.Println("Waiting for informer cache sync...")
	if !cache.WaitForCacheSync(ctx.Done(), nodeInformer.HasSynced) {
		return fmt.Errorf("failed to sync informer cache")
	}
	log.Println("Informer cache synced")

	// Initial reconciliation
	if err := c.reconcile(ctx); err != nil {
		log.Printf("ERROR: initial reconcile failed: %v", err)
	}

	// Block until context is cancelled
	<-ctx.Done()
	log.Println("Controller shutting down")
	return nil
}

// isWireGuardPeer returns true if the node is registered as a WireGuard peer.
// A peer must have the peer label and the public-key annotation.
func (c *Controller) isWireGuardPeer(node *corev1.Node) bool {
	if node.Labels == nil || node.Annotations == nil {
		return false
	}
	_, hasPeerLabel := node.Labels[c.config.labelPeer()]
	_, hasPublicKey := node.Annotations[c.config.annotationPublicKey()]
	return hasPeerLabel && hasPublicKey
}

// annotationsChanged returns true if the WireGuard-related annotations differ
// between the old and new node objects.
func (c *Controller) annotationsChanged(oldNode, newNode *corev1.Node) bool {
	keys := []string{
		c.config.annotationPublicKey(),
		c.config.annotationAllowedIPs(),
		c.config.annotationEndpoint(),
	}
	for _, key := range keys {
		oldVal := oldNode.Annotations[key]
		newVal := newNode.Annotations[key]
		if oldVal != newVal {
			return true
		}
	}
	return false
}

// reconcile lists all peer nodes and applies the current peer configuration
// to the WireGuard interface via `wg syncconf`.
func (c *Controller) reconcile(ctx context.Context) error {
	// List all nodes with the peer label
	peerLabelSelector := labels.Set{c.config.labelPeer(): "true"}.String()
	nodes, err := c.clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{
		LabelSelector: peerLabelSelector,
	})
	if err != nil {
		return fmt.Errorf("failed to list peer nodes: %w", err)
	}

	var peers []Peer
	for _, node := range nodes.Items {
		pubKey, ok := node.Annotations[c.config.annotationPublicKey()]
		if !ok || pubKey == "" {
			log.Printf("Skipping peer node %s: missing public key annotation", node.Name)
			continue
		}

		peer := Peer{
			PublicKey:           pubKey,
			PersistentKeepalive: 25, // default keepalive for NAT traversal
		}

		// Endpoint (optional)
		if endpoint, ok := node.Annotations[c.config.annotationEndpoint()]; ok && endpoint != "" {
			peer.Endpoint = endpoint
		}

		// Allowed IPs (optional, defaults to node's InternalIP/32)
		if allowedIPs, ok := node.Annotations[c.config.annotationAllowedIPs()]; ok && allowedIPs != "" {
			peer.AllowedIPs = splitAllowedIPs(allowedIPs)
		} else {
			// Default: use the node's InternalIP
			for _, addr := range node.Status.Addresses {
				if addr.Type == corev1.NodeInternalIP {
					peer.AllowedIPs = []string{addr.Address + "/32"}
					break
				}
			}
		}

		peers = append(peers, peer)
	}

	log.Printf("Reconciling %d peers", len(peers))

	// Generate full wg-quick config and reconfigure the interface
	config := GenerateFullConfig(c.config.PrivateKey, c.config.Address, c.config.ListenPort, c.config.InterfaceName, peers)
	if err := ReconfigureInterface(c.config.InterfaceName, config); err != nil {
		return fmt.Errorf("failed to reconfigure interface: %w", err)
	}

	log.Printf("Successfully reconfigured interface %s with %d peers", c.config.InterfaceName, len(peers))
	return nil
}
