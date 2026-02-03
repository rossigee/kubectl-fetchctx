package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

var verbose bool

func main() {
	hostname := flag.String("hostname", "", "K8s hostname (req)")
	clusterName := flag.String("cluster", "", "Cluster name (req)")
	dryRun := flag.Bool("dry-run", false, "Preview changes")
	flag.BoolVar(&verbose, "verbose", false, "Info logs")
	flag.Parse()

	if *hostname == "" || *clusterName == "" {
		log.Fatal("Usage: kubectl fetchctx --hostname=host --cluster=foo [--dry-run]")
	}

	kubeconfig := filepath.Join(os.Getenv("HOME"), ".kube", "config")
	tmpConfig := filepath.Join(os.TempDir(), *clusterName+"-kubeconfig")

	// 1. Backup
	bak := kubeconfig + ".bak-" + time.Now().Format("20060102-150405")
	if err := copyFile(kubeconfig, bak); err != nil {
		log.Printf("WARN: backup %v", err)
	} else if verbose {
		log.Printf("INFO: backup %s", bak)
	}

	// 2. Fetch remote
	if err := fetchRemote(*hostname, tmpConfig); err != nil {
		log.Fatal(err)
	}
	defer os.Remove(tmpConfig)

	// 3. Rename sections
	if err := renameConfig(tmpConfig, *clusterName); err != nil {
		log.Fatal(err)
	}

	// 4. Conflict
	if hasCluster(kubeconfig, *clusterName) {
		deleteResources(kubeconfig, *clusterName)
	}

	// 5. Merge
	newConfig := kubeconfig + ".new"
	if err := mergeConfigs(tmpConfig, kubeconfig, newConfig); err != nil {
		log.Fatal(err)
	}

	if *dryRun {
		fmt.Println("Dry-run diff:")
		cmd := exec.Command("diff", kubeconfig, newConfig)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		cmd.Run()
		os.Remove(newConfig)
	} else {
		os.Rename(kubeconfig, kubeconfig+".prev")
		os.Rename(newConfig, kubeconfig)
		fmt.Printf("Merged %s\n", *clusterName)
	}

	// 6. Show added context
	showContext(kubeconfig, *clusterName)
}

func showContext(configPath, cluster string) {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		log.Printf("WARN: load config to show context: %v", err)
		return
	}

	contextName := "kubernetes-admin@" + cluster
	if ctx, ok := cfg.Contexts[contextName]; ok {
		fmt.Printf("Added context: %s\n", contextName)
		fmt.Printf("  Cluster:   %s\n", ctx.Cluster)
		fmt.Printf("  User:      %s\n", ctx.AuthInfo)
		if ctx.Namespace != "" {
			fmt.Printf("  Namespace: %s\n", ctx.Namespace)
		}
	} else {
		log.Printf("WARN: context %s not found after merge", contextName)
	}
}

func fetchRemote(host, tmp string) error {
	if verbose {
		log.Printf("INFO: fetch %s → %s", host, tmp)
	}
	cmd := exec.Command("ssh", host, "sudo cat /etc/kubernetes/admin.conf")
	out, err := cmd.Output()
	if err != nil {
		log.Printf("FATAL: ssh fetch %s: %v", host, err)
		return err
	}
	return os.WriteFile(tmp, out, 0600)
}

func renameConfig(tmp, cluster string) error {
	if verbose {
		log.Printf("INFO: rename config for cluster %s", cluster)
	}

	cfg, err := clientcmd.LoadFromFile(tmp)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	newClusterName := cluster
	newUserName := "kubernetes-admin@" + cluster
	newContextName := "kubernetes-admin@" + cluster

	// Rename cluster (there's typically one: "kubernetes")
	newClusters := make(map[string]*clientcmdapi.Cluster)
	for _, clusterData := range cfg.Clusters {
		newClusters[newClusterName] = clusterData
		break // Take only the first cluster
	}
	cfg.Clusters = newClusters

	// Rename user (there's typically one: "kubernetes-admin")
	newAuthInfos := make(map[string]*clientcmdapi.AuthInfo)
	for _, authInfo := range cfg.AuthInfos {
		newAuthInfos[newUserName] = authInfo
		break // Take only the first user
	}
	cfg.AuthInfos = newAuthInfos

	// Rename context and update references
	newContexts := make(map[string]*clientcmdapi.Context)
	for _, ctx := range cfg.Contexts {
		ctx.Cluster = newClusterName
		ctx.AuthInfo = newUserName
		newContexts[newContextName] = ctx
		break // Take only the first context
	}
	cfg.Contexts = newContexts

	// Update current-context
	cfg.CurrentContext = newContextName

	if err := clientcmd.WriteToFile(*cfg, tmp); err != nil {
		return fmt.Errorf("write renamed config: %w", err)
	}
	return nil
}

func hasCluster(configPath, cluster string) bool {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return false
	}
	_, exists := cfg.Clusters[cluster]
	return exists
}

func deleteResources(configPath, cluster string) {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		log.Printf("WARN: load config for deletion: %v", err)
		return
	}

	contextName := "kubernetes-admin@" + cluster
	userName := "kubernetes-admin@" + cluster

	delete(cfg.Contexts, contextName)
	delete(cfg.Clusters, cluster)
	delete(cfg.AuthInfos, userName)

	if cfg.CurrentContext == contextName {
		cfg.CurrentContext = ""
	}

	if err := clientcmd.WriteToFile(*cfg, configPath); err != nil {
		log.Printf("WARN: write config after deletion: %v", err)
	}
}

func mergeConfigs(tmp, configPath, newConfig string) error {
	if verbose {
		log.Printf("INFO: merge %s + %s → %s", tmp, configPath, newConfig)
	}

	// Load both configs
	tmpCfg, err := clientcmd.LoadFromFile(tmp)
	if err != nil {
		return fmt.Errorf("load tmp config: %w", err)
	}

	mainCfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return fmt.Errorf("load main config: %w", err)
	}

	// Merge: add entries from tmpCfg into mainCfg
	for name, cluster := range tmpCfg.Clusters {
		mainCfg.Clusters[name] = cluster
	}
	for name, authInfo := range tmpCfg.AuthInfos {
		mainCfg.AuthInfos[name] = authInfo
	}
	for name, ctx := range tmpCfg.Contexts {
		mainCfg.Contexts[name] = ctx
	}

	// Write merged config
	if err := clientcmd.WriteToFile(*mainCfg, newConfig); err != nil {
		log.Printf("ERROR: write merged config %s: %v", newConfig, err)
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	if verbose {
		log.Printf("INFO: copy %s → %s", src, dst)
	}
	in, err := os.Open(src)
	if err != nil {
		log.Printf("ERROR: open %s: %v", src, err)
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		log.Printf("ERROR: create %s: %v", dst, err)
		return err
	}
	defer out.Close()
	if _, err = io.Copy(out, in); err != nil {
		log.Printf("ERROR: copy %s→%s: %v", src, dst, err)
		return err
	}
	if err := out.Close(); err != nil {
		log.Printf("ERROR: close %s: %v", dst, err)
		return err
	}
	return nil
}
