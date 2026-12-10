package kube_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hearth/internal/kube"
	"hearth/internal/kube/kubetest"
)

func ptr(s string) *string { return &s }

// inClusterOf makes the client as a pod would, from the stand-in's
// service account folder and the kubelet's variables.
func inClusterOf(t *testing.T, f *kubetest.Fake) (*kube.Client, string) {
	t.Helper()
	dir := f.ServiceAccountDir(t)
	host, port, _ := strings.Cut(strings.TrimPrefix(f.Server.URL, "https://"), ":")
	env := map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}
	c, err := kube.InClusterFrom(func(k string) string { return env[k] }, dir)
	if err != nil {
		t.Fatal(err)
	}
	return c, dir
}

// TestCreateReadPatch: the client made as in a pod (the CA from the
// mounted folder verifies the server) creates, reads and patches; each
// write gives a new version; a nil value removes its key.
func TestCreateReadPatch(t *testing.T) {
	f := kubetest.New(t, "hearth")
	c, _ := inClusterOf(t, f)
	ctx := context.Background()
	if c.Namespace() != "hearth" {
		t.Fatalf("namespace %q", c.Namespace())
	}
	if _, err := c.GetConfigMap(ctx, "guard"); !errors.Is(err, kube.ErrNotFound) {
		t.Fatalf("read before create: %v", err)
	}
	made, err := c.CreateConfigMap(ctx, &kube.ConfigMap{Metadata: kube.Meta{Name: "guard", Labels: map[string]string{"velero.io/exclude-from-backup": "true"}},
		Data: map[string]string{"current": "a", "next": "b"}})
	if err != nil || made.Metadata.ResourceVersion == "" {
		t.Fatalf("create: %+v, %v", made, err)
	}
	got, err := c.GetConfigMap(ctx, "guard")
	if err != nil || got.Data["current"] != "a" || got.Data["next"] != "b" || got.Metadata.ResourceVersion != made.Metadata.ResourceVersion {
		t.Fatalf("read: %+v, %v", got, err)
	}
	patched, err := c.PatchConfigMapData(ctx, "guard", got.Metadata.ResourceVersion, map[string]*string{"current": ptr("b"), "next": nil})
	if err != nil || patched.Metadata.ResourceVersion == got.Metadata.ResourceVersion {
		t.Fatalf("patch: %+v, %v", patched, err)
	}
	stored := f.Get("guard")
	if _, has := stored.Data["next"]; has || stored.Data["current"] != "b" || stored.Metadata.Labels["velero.io/exclude-from-backup"] != "true" {
		t.Fatalf("stored after the patch: %+v", stored)
	}
	if _, err := c.CreateConfigMap(ctx, &kube.ConfigMap{Metadata: kube.Meta{Name: "guard"}}); !errors.Is(err, kube.ErrConflict) {
		t.Fatalf("a second create: %v", err)
	}
}

// TestStaleVersionConflicts: a patch naming a version the object has
// moved on from is refused, and changes nothing.
func TestStaleVersionConflicts(t *testing.T) {
	f := kubetest.New(t, "hearth")
	c := f.Client(t)
	ctx := context.Background()
	f.Set("guard", map[string]string{"current": "a"})
	old := f.Get("guard").Metadata.ResourceVersion
	f.Set("guard", map[string]string{"current": "other writer"})
	if _, err := c.PatchConfigMapData(ctx, "guard", old, map[string]*string{"current": ptr("mine")}); !errors.Is(err, kube.ErrConflict) {
		t.Fatalf("a patch on a stale version: %v", err)
	}
	if v := f.Get("guard").Data["current"]; v != "other writer" {
		t.Fatalf("the refused patch wrote: %q", v)
	}
	f.Delete("guard")
	if _, err := c.PatchConfigMapData(ctx, "guard", old, map[string]*string{"current": ptr("mine")}); !errors.Is(err, kube.ErrNotFound) {
		t.Fatalf("a patch of a deleted object: %v", err)
	}
}

// TestForbiddenSaysWhy: a service account without the Role is an error
// carrying the API's own message, never a not-found.
func TestForbiddenSaysWhy(t *testing.T) {
	f := kubetest.New(t, "hearth")
	c := f.Client(t)
	f.Forbid(true)
	_, err := c.GetConfigMap(context.Background(), "guard")
	var api *kube.APIError
	if !errors.As(err, &api) || api.Code != http.StatusForbidden || errors.Is(err, kube.ErrNotFound) || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("a forbidden read: %v", err)
	}
}

// TestTokenReadEachCall: the kubelet renews the token in place; the
// client sends the file's present content, so a renewed token is used
// without a restart and an emptied one fails the call.
func TestTokenReadEachCall(t *testing.T) {
	f := kubetest.New(t, "hearth")
	c, dir := inClusterOf(t, f)
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	var api *kube.APIError
	if _, err := c.GetConfigMap(ctx, "guard"); !errors.As(err, &api) || api.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong token: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(kubetest.Token), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetConfigMap(ctx, "guard"); !errors.Is(err, kube.ErrNotFound) {
		t.Fatalf("the renewed token: %v", err)
	}
}

// TestInClusterNeedsAPod: outside a pod (no kubelet variables, no
// mounted service account) the client is not made, and says why.
func TestInClusterNeedsAPod(t *testing.T) {
	f := kubetest.New(t, "hearth")
	none := func(string) string { return "" }
	if _, err := kube.InClusterFrom(none, f.ServiceAccountDir(t)); err == nil || !strings.Contains(err.Error(), "KUBERNETES_SERVICE_HOST") {
		t.Fatalf("no kubelet variables: %v", err)
	}
	env := func(k string) string {
		return map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1", "KUBERNETES_SERVICE_PORT": "443"}[k]
	}
	if _, err := kube.InClusterFrom(env, t.TempDir()); err == nil || !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("no service account mounted: %v", err)
	}
	dir := f.ServiceAccountDir(t)
	if err := os.Remove(filepath.Join(dir, "token")); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.InClusterFrom(env, dir); err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("no token: %v", err)
	}
}

// TestOtherCAIsRefused: a server whose certificate the mounted CA did
// not sign is not talked to (the CA file holds another, made here).
func TestOtherCAIsRefused(t *testing.T) {
	f := kubetest.New(t, "hearth")
	dir := f.ServiceAccountDir(t)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "another cluster"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	host, port, _ := strings.Cut(strings.TrimPrefix(f.Server.URL, "https://"), ":")
	env := map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}
	c, err := kube.InClusterFrom(func(k string) string { return env[k] }, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetConfigMap(context.Background(), "guard"); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("a server the CA did not sign: %v", err)
	}
}
