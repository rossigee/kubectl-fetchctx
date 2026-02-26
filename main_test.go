package main

import (
	"os"
	"path/filepath"
	"testing"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func TestRenameConfig(t *testing.T) {
	// Create a temp kubeconfig with default names
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "kubeconfig")

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["kubernetes"] = &clientcmdapi.Cluster{
		Server:                   "https://10.0.0.1:6443",
		CertificateAuthorityData: []byte("fake-ca-data"),
	}
	cfg.AuthInfos["kubernetes-admin"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("fake-cert"),
		ClientKeyData:         []byte("fake-key"),
	}
	cfg.Contexts["kubernetes-admin@kubernetes"] = &clientcmdapi.Context{
		Cluster:  "kubernetes",
		AuthInfo: "kubernetes-admin",
	}
	cfg.CurrentContext = "kubernetes-admin@kubernetes"

	if err := clientcmd.WriteToFile(*cfg, tmpFile); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	// Run renameConfig
	opts := renameOptions{
		cluster:    "my-cluster",
		userPrefix: "kubernetes-admin@",
		namespace:  "",
	}
	if err := renameConfig(tmpFile, opts); err != nil {
		t.Fatalf("renameConfig failed: %v", err)
	}

	// Load and verify
	result, err := clientcmd.LoadFromFile(tmpFile)
	if err != nil {
		t.Fatalf("failed to load renamed config: %v", err)
	}

	// Check cluster was renamed
	if _, ok := result.Clusters["my-cluster"]; !ok {
		t.Error("expected cluster 'my-cluster' not found")
	}
	if _, ok := result.Clusters["kubernetes"]; ok {
		t.Error("old cluster 'kubernetes' should not exist")
	}

	// Check user was renamed
	if _, ok := result.AuthInfos["kubernetes-admin@my-cluster"]; !ok {
		t.Error("expected user 'kubernetes-admin@my-cluster' not found")
	}

	// Check context was renamed and references updated
	ctx, ok := result.Contexts["kubernetes-admin@my-cluster"]
	if !ok {
		t.Error("expected context 'kubernetes-admin@my-cluster' not found")
	} else {
		if ctx.Cluster != "my-cluster" {
			t.Errorf("context cluster = %q, want 'my-cluster'", ctx.Cluster)
		}
		if ctx.AuthInfo != "kubernetes-admin@my-cluster" {
			t.Errorf("context authinfo = %q, want 'kubernetes-admin@my-cluster'", ctx.AuthInfo)
		}
	}

	// Check current-context
	if result.CurrentContext != "kubernetes-admin@my-cluster" {
		t.Errorf("current-context = %q, want 'kubernetes-admin@my-cluster'", result.CurrentContext)
	}
}

func TestHasCluster(t *testing.T) {
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "kubeconfig")

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["existing-cluster"] = &clientcmdapi.Cluster{
		Server: "https://10.0.0.1:6443",
	}

	if err := clientcmd.WriteToFile(*cfg, tmpFile); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	if !hasCluster(tmpFile, "existing-cluster") {
		t.Error("hasCluster should return true for existing cluster")
	}

	if hasCluster(tmpFile, "nonexistent-cluster") {
		t.Error("hasCluster should return false for nonexistent cluster")
	}

	if hasCluster("/nonexistent/path", "any") {
		t.Error("hasCluster should return false for nonexistent file")
	}
}

func TestDeleteResources(t *testing.T) {
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "kubeconfig")

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["test-cluster"] = &clientcmdapi.Cluster{
		Server: "https://10.0.0.1:6443",
	}
	cfg.AuthInfos["kubernetes-admin@test-cluster"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("fake-cert"),
	}
	cfg.Contexts["kubernetes-admin@test-cluster"] = &clientcmdapi.Context{
		Cluster:  "test-cluster",
		AuthInfo: "kubernetes-admin@test-cluster",
	}
	cfg.CurrentContext = "kubernetes-admin@test-cluster"

	// Add another cluster that should remain
	cfg.Clusters["other-cluster"] = &clientcmdapi.Cluster{
		Server: "https://10.0.0.2:6443",
	}

	if err := clientcmd.WriteToFile(*cfg, tmpFile); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	// Delete resources for test-cluster
	if err := deleteResources(tmpFile, "test-cluster", "kubernetes-admin@"); err != nil {
		t.Fatalf("deleteResources failed: %v", err)
	}

	// Load and verify
	result, err := clientcmd.LoadFromFile(tmpFile)
	if err != nil {
		t.Fatalf("failed to load config after deletion: %v", err)
	}

	if _, ok := result.Clusters["test-cluster"]; ok {
		t.Error("cluster 'test-cluster' should have been deleted")
	}
	if _, ok := result.AuthInfos["kubernetes-admin@test-cluster"]; ok {
		t.Error("user 'kubernetes-admin@test-cluster' should have been deleted")
	}
	if _, ok := result.Contexts["kubernetes-admin@test-cluster"]; ok {
		t.Error("context 'kubernetes-admin@test-cluster' should have been deleted")
	}
	if result.CurrentContext != "" {
		t.Errorf("current-context should be cleared, got %q", result.CurrentContext)
	}

	// Other cluster should remain
	if _, ok := result.Clusters["other-cluster"]; !ok {
		t.Error("cluster 'other-cluster' should still exist")
	}
}

func TestMergeConfigs(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "source")
	dstFile := filepath.Join(tmpDir, "dest")
	outFile := filepath.Join(tmpDir, "merged")

	// Source config (new cluster to add)
	srcCfg := clientcmdapi.NewConfig()
	srcCfg.Clusters["new-cluster"] = &clientcmdapi.Cluster{
		Server: "https://new.example.com:6443",
	}
	srcCfg.AuthInfos["kubernetes-admin@new-cluster"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("new-cert"),
	}
	srcCfg.Contexts["kubernetes-admin@new-cluster"] = &clientcmdapi.Context{
		Cluster:  "new-cluster",
		AuthInfo: "kubernetes-admin@new-cluster",
	}

	// Destination config (existing cluster)
	dstCfg := clientcmdapi.NewConfig()
	dstCfg.Clusters["existing-cluster"] = &clientcmdapi.Cluster{
		Server: "https://existing.example.com:6443",
	}
	dstCfg.AuthInfos["kubernetes-admin@existing-cluster"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("existing-cert"),
	}
	dstCfg.Contexts["kubernetes-admin@existing-cluster"] = &clientcmdapi.Context{
		Cluster:  "existing-cluster",
		AuthInfo: "kubernetes-admin@existing-cluster",
	}
	dstCfg.CurrentContext = "kubernetes-admin@existing-cluster"

	if err := clientcmd.WriteToFile(*srcCfg, srcFile); err != nil {
		t.Fatalf("failed to write source config: %v", err)
	}
	if err := clientcmd.WriteToFile(*dstCfg, dstFile); err != nil {
		t.Fatalf("failed to write dest config: %v", err)
	}

	// Merge
	if err := mergeConfigs(srcFile, dstFile, outFile); err != nil {
		t.Fatalf("mergeConfigs failed: %v", err)
	}

	// Load and verify
	result, err := clientcmd.LoadFromFile(outFile)
	if err != nil {
		t.Fatalf("failed to load merged config: %v", err)
	}

	// Should have both clusters
	if _, ok := result.Clusters["new-cluster"]; !ok {
		t.Error("merged config should contain 'new-cluster'")
	}
	if _, ok := result.Clusters["existing-cluster"]; !ok {
		t.Error("merged config should contain 'existing-cluster'")
	}

	// Should have both users
	if _, ok := result.AuthInfos["kubernetes-admin@new-cluster"]; !ok {
		t.Error("merged config should contain user 'kubernetes-admin@new-cluster'")
	}
	if _, ok := result.AuthInfos["kubernetes-admin@existing-cluster"]; !ok {
		t.Error("merged config should contain user 'kubernetes-admin@existing-cluster'")
	}

	// Should have both contexts
	if _, ok := result.Contexts["kubernetes-admin@new-cluster"]; !ok {
		t.Error("merged config should contain context 'kubernetes-admin@new-cluster'")
	}
	if _, ok := result.Contexts["kubernetes-admin@existing-cluster"]; !ok {
		t.Error("merged config should contain context 'kubernetes-admin@existing-cluster'")
	}
}

func TestCopyFile(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "source")
	dstFile := filepath.Join(tmpDir, "dest")

	content := []byte("test content for copy")
	if err := os.WriteFile(srcFile, content, 0600); err != nil {
		t.Fatalf("failed to write source file: %v", err)
	}

	if err := copyFile(srcFile, dstFile); err != nil {
		t.Fatalf("copyFile failed: %v", err)
	}

	result, err := os.ReadFile(dstFile)
	if err != nil {
		t.Fatalf("failed to read dest file: %v", err)
	}

	if string(result) != string(content) {
		t.Errorf("copied content = %q, want %q", result, content)
	}

	// Test copy nonexistent file
	if err := copyFile("/nonexistent/file", dstFile); err == nil {
		t.Error("copyFile should fail for nonexistent source")
	}
}

func TestKubeconfigPath(t *testing.T) {
	t.Run("respects KUBECONFIG env var", func(t *testing.T) {
		t.Setenv("KUBECONFIG", "/custom/path/config")
		got, err := kubeconfigPath()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "/custom/path/config" {
			t.Errorf("got %q, want /custom/path/config", got)
		}
	})

	t.Run("uses first path from colon-separated KUBECONFIG", func(t *testing.T) {
		t.Setenv("KUBECONFIG", "/first/config:/second/config")
		got, err := kubeconfigPath()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "/first/config" {
			t.Errorf("got %q, want /first/config", got)
		}
	})

	t.Run("falls back to ~/.kube/config", func(t *testing.T) {
		t.Setenv("KUBECONFIG", "")
		got, err := kubeconfigPath()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == "" {
			t.Error("expected non-empty path")
		}
	})
}

func TestSortedKeys(t *testing.T) {
	t.Run("returns sorted keys", func(t *testing.T) {
		m := map[string]int{"z": 1, "a": 2, "m": 3}
		keys := sortedKeys(m)
		if len(keys) != 3 {
			t.Errorf("got %d keys, want 3", len(keys))
		}
		if keys[0] != "a" || keys[1] != "m" || keys[2] != "z" {
			t.Errorf("got %v, want [a m z]", keys)
		}
	})

	t.Run("handles empty map", func(t *testing.T) {
		m := map[string]int{}
		keys := sortedKeys(m)
		if len(keys) != 0 {
			t.Errorf("got %d keys, want 0", len(keys))
		}
	})

	t.Run("handles single entry", func(t *testing.T) {
		m := map[string]string{"only": "value"}
		keys := sortedKeys(m)
		if len(keys) != 1 || keys[0] != "only" {
			t.Errorf("got %v, want [only]", keys)
		}
	})
}

func TestShowContext(t *testing.T) {
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "kubeconfig")

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["my-cluster"] = &clientcmdapi.Cluster{
		Server: "https://10.0.0.1:6443",
	}
	cfg.AuthInfos["kubernetes-admin@my-cluster"] = &clientcmdapi.AuthInfo{
		ClientCertificateData: []byte("fake-cert"),
	}
	cfg.Contexts["kubernetes-admin@my-cluster"] = &clientcmdapi.Context{
		Cluster:   "my-cluster",
		AuthInfo:  "kubernetes-admin@my-cluster",
		Namespace: "default",
	}
	cfg.CurrentContext = "kubernetes-admin@my-cluster"

	if err := clientcmd.WriteToFile(*cfg, tmpFile); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	t.Run("shows context with namespace", func(t *testing.T) {
		showContext(tmpFile, "my-cluster", "kubernetes-admin@")
	})

	t.Run("handles missing config file", func(t *testing.T) {
		showContext("/nonexistent/path", "my-cluster", "kubernetes-admin@")
	})

	t.Run("handles missing context", func(t *testing.T) {
		showContext(tmpFile, "nonexistent-cluster", "kubernetes-admin@")
	})
}

func TestSetCurrentContext(t *testing.T) {
	tmpDir := t.TempDir()
	tmpFile := filepath.Join(tmpDir, "kubeconfig")

	cfg := clientcmdapi.NewConfig()
	cfg.Clusters["my-cluster"] = &clientcmdapi.Cluster{
		Server: "https://10.0.0.1:6443",
	}
	cfg.AuthInfos["kubernetes-admin@my-cluster"] = &clientcmdapi.AuthInfo{}
	cfg.Contexts["kubernetes-admin@my-cluster"] = &clientcmdapi.Context{
		Cluster:  "my-cluster",
		AuthInfo: "kubernetes-admin@my-cluster",
	}

	if err := clientcmd.WriteToFile(*cfg, tmpFile); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	if err := setCurrentContext(tmpFile, "kubernetes-admin@my-cluster"); err != nil {
		t.Fatalf("setCurrentContext failed: %v", err)
	}

	result, err := clientcmd.LoadFromFile(tmpFile)
	if err != nil {
		t.Fatalf("failed to load config: %v", err)
	}
	if result.CurrentContext != "kubernetes-admin@my-cluster" {
		t.Errorf("current-context = %q, want kubernetes-admin@my-cluster", result.CurrentContext)
	}

	if err := setCurrentContext(tmpFile, "nonexistent"); err == nil {
		t.Error("expected error for nonexistent context")
	}
}
