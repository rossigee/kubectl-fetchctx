package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

var (
	verbose     bool
	version     = "dev"
	sshUser     string
	sshPort     string
	sshKey      string
	remotePath  string
	userPrefix  string
	setCurrent  bool
	yesConfirm  bool
	keepBackups int
)

type fetchOptions struct {
	host       string
	remotePath string
	sshUser    string
	sshPort    string
	sshKey     string
}

type renameOptions struct {
	cluster    string
	userPrefix string
	namespace  string
}

func main() {
	hostname := flag.String("hostname", "", "K8s hostname (req)")
	clusterName := flag.String("cluster", "", "Cluster name (req)")
	dryRun := flag.Bool("dry-run", false, "Preview changes")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.StringVar(&sshUser, "ssh-user", "", "SSH user (default: current user)")
	flag.StringVar(&sshPort, "ssh-port", "", "SSH port (default: 22)")
	flag.StringVar(&sshKey, "ssh-key", "", "SSH private key path")
	flag.StringVar(&remotePath, "remote-path", "/etc/kubernetes/admin.conf", "Remote kubeconfig path")
	flag.StringVar(&userPrefix, "user-prefix", "kubernetes-admin@", "User name prefix")
	namespace := flag.String("namespace", "", "Default namespace for context")
	flag.BoolVar(&setCurrent, "set-current", false, "Switch to new context after merge")
	flag.BoolVar(&yesConfirm, "yes", false, "Skip confirmation prompt")
	flag.IntVar(&keepBackups, "keep-backups", 0, "Number of backups to keep (0=all)")
	flag.BoolVar(&verbose, "verbose", false, "Info logs")
	flag.Parse()

	if *showVersion {
		fmt.Printf("kubectl-fetchctx %s\n", version)
		os.Exit(0)
	}

	if *hostname == "" || *clusterName == "" {
		log.Fatal("Usage: kubectl fetchctx --hostname=host --cluster=foo [--dry-run]")
	}

	if !*dryRun && !yesConfirm {
		fmt.Printf("Fetch and merge context for cluster %q from %s? [y/N]: ", *clusterName, *hostname)
		var response string
		if _, err := fmt.Scanln(&response); err != nil || (response != "y" && response != "Y") {
			fmt.Println("Aborted.")
			os.Exit(0)
		}
	}

	kubeconfig, err := kubeconfigPath()
	if err != nil {
		log.Fatalf("get kubeconfig path: %v", err)
	}

	// Cleanup old backups
	if !*dryRun && keepBackups > 0 {
		cleanupBackups(kubeconfig, keepBackups)
	}

	// Use a non-predictable temp file path to avoid collisions
	tmpFile, err := os.CreateTemp("", *clusterName+"-kubeconfig-*")
	if err != nil {
		log.Fatalf("create temp file: %v", err)
	}
	tmpFile.Close()
	tmpConfig := tmpFile.Name()

	// 1. Backup (skip on dry-run — no side effects)
	if !*dryRun {
		bak := kubeconfig + ".bak-" + time.Now().Format("20060102-150405")
		if err := copyFile(kubeconfig, bak); err != nil {
			log.Printf("WARN: backup: %v", err)
		} else if verbose {
			log.Printf("INFO: backup %s", bak)
		}
	}

	// 2. Fetch remote
	remoteOpts := fetchOptions{
		host:       *hostname,
		remotePath: remotePath,
		sshUser:    sshUser,
		sshPort:    sshPort,
		sshKey:     sshKey,
	}
	if err := fetchRemote(tmpConfig, remoteOpts); err != nil {
		log.Fatal(err)
	}
	defer os.Remove(tmpConfig)

	// 3. Rename sections
	renameOpts := renameOptions{
		cluster:    *clusterName,
		userPrefix: userPrefix,
		namespace:  *namespace,
	}
	if err := renameConfig(tmpConfig, renameOpts); err != nil {
		log.Fatal(err)
	}

	// 4. Remove conflicting entries
	if hasCluster(kubeconfig, *clusterName) {
		if err := deleteResources(kubeconfig, *clusterName, userPrefix); err != nil {
			log.Fatalf("remove existing cluster %s: %v", *clusterName, err)
		}
	}

	// 5. Merge
	newConfig := kubeconfig + ".new"
	if err := mergeConfigs(tmpConfig, kubeconfig, newConfig); err != nil {
		log.Fatal(err)
	}

	if *dryRun {
		showDryRunDiff(kubeconfig, newConfig)
		os.Remove(newConfig)
	} else {
		if err := os.Rename(kubeconfig, kubeconfig+".prev"); err != nil {
			log.Fatalf("rename current config: %v", err)
		}
		if err := os.Rename(newConfig, kubeconfig); err != nil {
			if rerr := os.Rename(kubeconfig+".prev", kubeconfig); rerr != nil {
				log.Printf("ERROR: failed to restore config: %v", rerr)
			}
			log.Fatalf("rename new config: %v", err)
		}
		fmt.Printf("Merged %s\n", *clusterName)

		// 6. Show added context
		showContext(kubeconfig, *clusterName, userPrefix)

		// 7. Set current context if requested
		if setCurrent {
			if err := setCurrentContext(kubeconfig, userPrefix+*clusterName); err != nil {
				log.Printf("WARN: set current context: %v", err)
			} else {
				fmt.Printf("Switched to context %q\n", userPrefix+*clusterName)
			}
		}
	}
}

// kubeconfigPath returns the kubeconfig path, respecting $KUBECONFIG then ~/.kube/config.
func kubeconfigPath() (string, error) {
	if kc := os.Getenv("KUBECONFIG"); kc != "" {
		paths := filepath.SplitList(kc)
		if len(paths) > 0 && paths[0] != "" {
			return paths[0], nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	return filepath.Join(home, ".kube", "config"), nil
}

// showDryRunDiff shows a diff between original and merged config if diff is available.
func showDryRunDiff(original, merged string) {
	diffPath, err := exec.LookPath("diff")
	if err != nil {
		fmt.Printf("(diff not available; merged config written to %s)\n", merged)
		return
	}
	fmt.Println("Dry-run diff:")
	cmd := exec.Command(diffPath, original, merged)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() > 1 {
			log.Printf("WARN: diff: %v", err)
		}
	}
}

func showContext(configPath, cluster, userPrefix string) {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		log.Printf("WARN: load config to show context: %v", err)
		return
	}

	contextName := userPrefix + cluster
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

func fetchRemote(tmp string, opts fetchOptions) error {
	if verbose {
		log.Printf("INFO: fetch %s:%s → %s", opts.host, opts.remotePath, tmp)
	}

	args := []string{}
	if opts.sshUser != "" {
		args = append(args, "-l", opts.sshUser)
	}
	if opts.sshPort != "" {
		args = append(args, "-p", opts.sshPort)
	}
	if opts.sshKey != "" {
		args = append(args, "-i", opts.sshKey)
	}
	args = append(args, opts.host, "sudo cat "+opts.remotePath)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", args...)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("ssh fetch %s: %w", opts.host, err)
	}
	return os.WriteFile(tmp, out, 0600)
}

func renameConfig(tmp string, opts renameOptions) error {
	if verbose {
		log.Printf("INFO: rename config for cluster %s", opts.cluster)
	}

	cfg, err := clientcmd.LoadFromFile(tmp)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	newClusterName := opts.cluster
	newUserName := opts.userPrefix + opts.cluster
	newContextName := opts.userPrefix + opts.cluster

	newClusters := make(map[string]*clientcmdapi.Cluster)
	if len(cfg.Clusters) > 0 {
		newClusters[newClusterName] = cfg.Clusters[sortedKeys(cfg.Clusters)[0]]
	}
	cfg.Clusters = newClusters

	newAuthInfos := make(map[string]*clientcmdapi.AuthInfo)
	if len(cfg.AuthInfos) > 0 {
		newAuthInfos[newUserName] = cfg.AuthInfos[sortedKeys(cfg.AuthInfos)[0]]
	}
	cfg.AuthInfos = newAuthInfos

	newContexts := make(map[string]*clientcmdapi.Context)
	if len(cfg.Contexts) > 0 {
		ctx := cfg.Contexts[sortedKeys(cfg.Contexts)[0]]
		ctx.Cluster = newClusterName
		ctx.AuthInfo = newUserName
		if opts.namespace != "" {
			ctx.Namespace = opts.namespace
		}
		newContexts[newContextName] = ctx
	}
	cfg.Contexts = newContexts

	cfg.CurrentContext = newContextName

	if err := clientcmd.WriteToFile(*cfg, tmp); err != nil {
		return fmt.Errorf("write renamed config: %w", err)
	}
	return nil
}

// sortedKeys returns the keys of a map in sorted order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func hasCluster(configPath, cluster string) bool {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return false
	}
	_, exists := cfg.Clusters[cluster]
	return exists
}

func deleteResources(configPath, cluster, userPrefix string) error {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return fmt.Errorf("load config for deletion: %w", err)
	}

	contextName := userPrefix + cluster
	userName := userPrefix + cluster

	delete(cfg.Contexts, contextName)
	delete(cfg.Clusters, cluster)
	delete(cfg.AuthInfos, userName)

	if cfg.CurrentContext == contextName {
		cfg.CurrentContext = ""
	}

	if err := clientcmd.WriteToFile(*cfg, configPath); err != nil {
		return fmt.Errorf("write config after deletion: %w", err)
	}
	return nil
}

func mergeConfigs(tmp, configPath, newConfig string) error {
	if verbose {
		log.Printf("INFO: merge %s + %s → %s", tmp, configPath, newConfig)
	}

	tmpCfg, err := clientcmd.LoadFromFile(tmp)
	if err != nil {
		return fmt.Errorf("load tmp config: %w", err)
	}

	mainCfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return fmt.Errorf("load main config: %w", err)
	}

	for name, cluster := range tmpCfg.Clusters {
		mainCfg.Clusters[name] = cluster
	}
	for name, authInfo := range tmpCfg.AuthInfos {
		mainCfg.AuthInfos[name] = authInfo
	}
	for name, ctx := range tmpCfg.Contexts {
		mainCfg.Contexts[name] = ctx
	}

	if err := clientcmd.WriteToFile(*mainCfg, newConfig); err != nil {
		return fmt.Errorf("write merged config %s: %w", newConfig, err)
	}
	return nil
}

func copyFile(src, dst string) error {
	if verbose {
		log.Printf("INFO: copy %s → %s", src, dst)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func cleanupBackups(kubeconfig string, keep int) {
	dir := filepath.Dir(kubeconfig)
	pattern := filepath.Base(kubeconfig) + ".bak-*"
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		log.Printf("WARN: list backups: %v", err)
		return
	}
	if len(matches) <= keep {
		return
	}
	sort.Strings(matches)
	toDelete := matches[:len(matches)-keep]
	for _, f := range toDelete {
		if err := os.Remove(f); err != nil {
			log.Printf("WARN: remove backup %s: %v", f, err)
		} else if verbose {
			log.Printf("INFO: removed backup %s", f)
		}
	}
}

func setCurrentContext(configPath, contextName string) error {
	cfg, err := clientcmd.LoadFromFile(configPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if _, ok := cfg.Contexts[contextName]; !ok {
		return fmt.Errorf("context %q not found", contextName)
	}
	cfg.CurrentContext = contextName
	if err := clientcmd.WriteToFile(*cfg, configPath); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}
