// Package kube is the little of the Kubernetes API Hearth needs: one
// ConfigMap read, created and patched from inside a pod with the pod's
// own service account. Its one user is the sync restore guard in a
// cluster (internal/changes outside_kube.go, SYNC_RESTORE_GUARD=kubernetes),
// which keeps its outside value in that ConfigMap.
//
// It is written by hand over net/http rather than with client-go: three
// calls on one kind of object do not justify client-go's dependency tree
// and binary size, and the whole of what Hearth asks of the API stays
// readable here (docs/decisions.md, "The restore guard in a cluster").
//
// Optimistic concurrency is the API's own: every object carries a
// resourceVersion, a patch that names one is refused with 409 Conflict
// once the object has moved on, and a create of a name that exists is
// refused with 409 AlreadyExists. Both come back as ErrConflict.
package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hearth/internal/netguard"
)

// ServiceAccountDir is where the kubelet mounts a pod's service account:
// its token (renewed in place by the kubelet), the cluster's CA and the
// pod's namespace.
const ServiceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// ErrNotFound: the object does not exist (404).
var ErrNotFound = errors.New("kube: not found")

// ErrConflict: the object moved on since the version a write named, or a
// create found it already made (409).
var ErrConflict = errors.New("kube: conflict")

// APIError is an answer of the API other than success: its status, and
// the reason and message of the Status object it sent.
type APIError struct {
	Op      string // what was asked, e.g. "get configmap hearth/x"
	Code    int
	Reason  string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("kubernetes API: %s: %d %s: %s", e.Op, e.Code, e.Reason, e.Message)
}

// Is lets errors.Is match ErrNotFound and ErrConflict by status.
func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && e.Code == http.StatusNotFound ||
		target == ErrConflict && e.Code == http.StatusConflict
}

// Client calls the API of the cluster the pod runs in, in the pod's
// namespace, as the pod's service account.
type Client struct {
	base      string // https://host:port
	namespace string
	tokenFile string
	http      *http.Client
}

// InCluster makes the client the way every in-cluster client does: the
// API's address from KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT,
// which the kubelet sets in every pod (they are the cluster's, not
// settings of Hearth's), and the token, the CA and the namespace from
// ServiceAccountDir. Anything missing is an error that says what: a pod
// without a mounted service account cannot keep the guard's value.
func InCluster() (*Client, error) {
	return inCluster(os.Getenv, ServiceAccountDir)
}

// inCluster is InCluster with the environment and the folder given
// (tests).
func inCluster(getenv func(string) string, dir string) (*Client, error) {
	host, port := getenv("KUBERNETES_SERVICE_HOST"), getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, errors.New("kube: KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are not set: not running in a Kubernetes pod")
	}
	ns, err := os.ReadFile(filepath.Join(dir, "namespace"))
	if err != nil {
		return nil, fmt.Errorf("kube: the pod's namespace (is a service account mounted? automountServiceAccountToken): %w", err)
	}
	caPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, fmt.Errorf("kube: the cluster's CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("kube: %s holds no certificate", filepath.Join(dir, "ca.crt"))
	}
	tokenFile := filepath.Join(dir, "token")
	if _, err := readToken(tokenFile); err != nil {
		return nil, err
	}
	hc := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext:         netguard.Dialer(10 * time.Second).DialContext,
			TLSClientConfig:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns:        2,
			IdleConnTimeout:     90 * time.Second,
		},
	}
	return New("https://"+net.JoinHostPort(host, port), strings.TrimSpace(string(ns)), tokenFile, hc), nil
}

// New makes a client for the API at base (https://host:port) in
// namespace, sending the token read from tokenFile at each call (the
// kubelet renews a projected token in place, about hourly).
func New(base, namespace, tokenFile string, hc *http.Client) *Client {
	return &Client{base: strings.TrimRight(base, "/"), namespace: namespace, tokenFile: tokenFile, http: hc}
}

// Namespace is the namespace the client works in.
func (c *Client) Namespace() string { return c.namespace }

// ConfigMap is the part of a ConfigMap Hearth reads and writes.
type ConfigMap struct {
	APIVersion string            `json:"apiVersion,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Metadata   Meta              `json:"metadata"`
	Data       map[string]string `json:"data,omitempty"`
}

// Meta is an object's name, labels and version.
type Meta struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace,omitempty"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
	Annotations     map[string]string `json:"annotations,omitempty"`
}

// GetConfigMap reads the ConfigMap name; ErrNotFound when there is none.
func (c *Client) GetConfigMap(ctx context.Context, name string) (*ConfigMap, error) {
	var cm ConfigMap
	err := c.do(ctx, http.MethodGet, c.path(name), "", nil, &cm, "get configmap "+c.namespace+"/"+name)
	return &cm, err
}

// CreateConfigMap makes cm in the client's namespace; ErrConflict when one
// of its name exists already.
func (c *Client) CreateConfigMap(ctx context.Context, cm *ConfigMap) (*ConfigMap, error) {
	body := *cm
	body.APIVersion, body.Kind, body.Metadata.Namespace = "v1", "ConfigMap", c.namespace
	var out ConfigMap
	err := c.do(ctx, http.MethodPost, c.path(""), "application/json", body, &out, "create configmap "+c.namespace+"/"+cm.Metadata.Name)
	return &out, err
}

// PatchConfigMapData sets the ConfigMap's data keys to the values given,
// a nil value removing its key, only if the object is still at version
// (a JSON merge patch naming metadata.resourceVersion, which the API
// takes as a precondition); ErrConflict once it moved on, ErrNotFound when
// it was deleted. Labels and annotations someone else set are kept.
func (c *Client) PatchConfigMapData(ctx context.Context, name, version string, data map[string]*string) (*ConfigMap, error) {
	if version == "" {
		return nil, errors.New("kube: a patch needs the version it applies to")
	}
	patch := map[string]any{
		"metadata": map[string]string{"resourceVersion": version},
		"data":     data,
	}
	var out ConfigMap
	err := c.do(ctx, http.MethodPatch, c.path(name), "application/merge-patch+json", patch, &out, "patch configmap "+c.namespace+"/"+name)
	return &out, err
}

func (c *Client) path(name string) string {
	p := "/api/v1/namespaces/" + url.PathEscape(c.namespace) + "/configmaps"
	if name != "" {
		p += "/" + url.PathEscape(name)
	}
	return p
}

// do sends one request and decodes a success into out, or the API's
// Status into an *APIError.
func (c *Client) do(ctx context.Context, method, path, contentType string, in, out any, op string) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	token, err := readToken(c.tokenFile)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("kubernetes API: %s: %w", op, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("kubernetes API: %s: %w", op, err)
	}
	if resp.StatusCode/100 != 2 {
		e := &APIError{Op: op, Code: resp.StatusCode, Reason: http.StatusText(resp.StatusCode)}
		var st struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &st) == nil && st.Message != "" {
			e.Reason, e.Message = st.Reason, st.Message
		} else {
			e.Message = strings.TrimSpace(string(raw))
		}
		return e
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("kubernetes API: %s: %w", op, err)
	}
	return nil
}

// readToken reads the service account's token, as the kubelet last
// wrote it.
func readToken(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("kube: the service account's token: %w", err)
	}
	t := strings.TrimSpace(string(raw))
	if t == "" {
		return "", fmt.Errorf("kube: the service account's token %s is empty", file)
	}
	return t, nil
}
