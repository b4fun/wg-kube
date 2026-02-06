package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func main() {
	var (
		annotationPrefix string
		listenPort       int
		address          string
		allowedIPs       string
		nodeName         string
		interfaceName    string
		privateKeyFile   string
		endpoint         string
		kubeconfig       string
	)

	flag.StringVar(&annotationPrefix, "annotation-prefix", "wireguard.kube/", "Annotation/label prefix for WireGuard metadata")
	flag.IntVar(&listenPort, "listen-port", 51820, "WireGuard listen port")
	flag.StringVar(&address, "address", "100.96.0.1/32", "WireGuard interface address (CIDR)")
	flag.StringVar(&allowedIPs, "allowed-ips", "", "CIDRs the hub advertises to spokes (published as annotation; defaults to --address)")
	flag.StringVar(&nodeName, "node-name", os.Getenv("NODE_NAME"), "Kubernetes node name (defaults to NODE_NAME env var)")
	flag.StringVar(&interfaceName, "interface", "wg0", "WireGuard interface name")
	flag.StringVar(&privateKeyFile, "private-key-file", "", "Path to WireGuard private key file (generates new key if unset)")
	flag.StringVar(&endpoint, "endpoint", "", "Override endpoint IP (auto-discovered from node ExternalIP if unset)")
	flag.StringVar(&kubeconfig, "kubeconfig", "", "Path to kubeconfig (uses in-cluster config if unset)")
	flag.Parse()

	// Default allowed-ips to the hub's own WireGuard address
	if allowedIPs == "" {
		allowedIPs = address
	}

	if nodeName == "" {
		log.Fatal("--node-name or NODE_NAME environment variable is required")
	}

	// Set up context with signal handling for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		log.Printf("Received signal %s, shutting down...", sig)
		cancel()
	}()

	// Build Kubernetes client
	clientset, err := buildClientset(kubeconfig)
	if err != nil {
		log.Fatalf("Failed to create Kubernetes client: %v", err)
	}

	// Load or generate WireGuard key pair
	var privateKey, publicKey string
	if privateKeyFile != "" {
		keyData, err := os.ReadFile(privateKeyFile)
		if err != nil {
			log.Fatalf("Failed to read private key file: %v", err)
		}
		privateKey = string(keyData)
		// Derive public key from private key
		kp, err := DerivePublicKey(privateKey)
		if err != nil {
			log.Fatalf("Failed to derive public key: %v", err)
		}
		publicKey = kp
	} else {
		kp, err := GenerateKeyPair()
		if err != nil {
			log.Fatalf("Failed to generate key pair: %v", err)
		}
		privateKey = kp.PrivateKey
		publicKey = kp.PublicKey
		log.Printf("Generated new WireGuard key pair")
	}

	log.Printf("Public key: %s", publicKey)

	// Discover endpoint IP from node if not overridden
	if endpoint == "" {
		discovered, err := DiscoverExternalIP(ctx, clientset, nodeName)
		if err != nil {
			log.Fatalf("Failed to discover external IP: %v", err)
		}
		endpoint = discovered
	}
	log.Printf("Hub endpoint: %s:%d", endpoint, listenPort)

	// Set up the WireGuard interface (no peers initially; the controller adds them)
	if err := SetupInterface(interfaceName, address, listenPort, privateKey, nil); err != nil {
		log.Fatalf("Failed to set up WireGuard interface: %v", err)
	}

	// Ensure interface is cleaned up on exit
	defer func() {
		log.Println("Tearing down WireGuard interface...")
		if err := TeardownInterface(interfaceName); err != nil {
			log.Printf("WARNING: failed to tear down interface: %v", err)
		}
	}()

	// Annotate the hub node with our public key, endpoint, and allowed IPs
	hubAnnotations := map[string]string{
		annotationPrefix + "public-key":  publicKey,
		annotationPrefix + "endpoint":    fmt.Sprintf("%s:%d", endpoint, listenPort),
		annotationPrefix + "allowed-ips": allowedIPs,
	}
	if err := AnnotateNode(ctx, clientset, nodeName, hubAnnotations); err != nil {
		log.Fatalf("Failed to annotate hub node: %v", err)
	}

	// Label the hub node
	hubLabels := map[string]string{
		annotationPrefix + "hub": "true",
	}
	if err := LabelNode(ctx, clientset, nodeName, hubLabels); err != nil {
		log.Fatalf("Failed to label hub node: %v", err)
	}

	// Build and run the controller
	config := ControllerConfig{
		AnnotationPrefix: annotationPrefix,
		InterfaceName:    interfaceName,
		ListenPort:       listenPort,
		Address:          address,
		NodeName:         nodeName,
		PrivateKey:       privateKey,
		PublicKey:        publicKey,
	}

	ctrl := NewController(clientset, config)
	log.Println("Starting WireGuard hub controller...")
	if err := ctrl.Run(ctx); err != nil {
		log.Fatalf("Controller error: %v", err)
	}
}

// buildClientset creates a Kubernetes clientset from kubeconfig or in-cluster config.
func buildClientset(kubeconfig string) (kubernetes.Interface, error) {
	var config *rest.Config
	var err error

	if kubeconfig != "" {
		config, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
	} else {
		config, err = rest.InClusterConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("failed to build config: %w", err)
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create clientset: %w", err)
	}

	return clientset, nil
}
