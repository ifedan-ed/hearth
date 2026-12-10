// Package kubetest is a stand-in for the Kubernetes API's ConfigMaps in
// one namespace, for the tests of internal/kube and of the restore guard
// that keeps its value there (internal/changes). It is served over TLS
// with a bearer token, as the real API is, and keeps what the real API
// promises about versions: every write gives the object a new
// resourceVersion, a patch naming an older one is refused with 409
// Conflict, and a create of a name that exists with 409 AlreadyExists.
package kubetest

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"hearth/internal/kube"
)

// Token is the bearer token the stand-in accepts.
const Token = "kubetest-token"

// Fake is the stand-in API.
type Fake struct {
	Server    *httptest.Server
	Namespace string

	mu      sync.Mutex
	objects map[string]*kube.ConfigMap
	version int
	// forbidden: every request is answered 403, as for a service account
	// without the Role.
	forbidden bool
	// before, when set, runs before each request is handled (outside the
	// lock), so a test can change the object as another writer would.
	before func(method string)
	// Requests counts the requests by method.
	requests map[string]int
}

// New starts a stand-in for namespace; it stops with the test.
func New(t testing.TB, namespace string) *Fake {
	t.Helper()
	f := &Fake{Namespace: namespace, objects: map[string]*kube.ConfigMap{}, requests: map[string]int{}}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Server.Close)
	return f
}

// Client is a kube.Client for the stand-in, with the token in a file of
// the test's.
func (f *Fake) Client(t testing.TB) *kube.Client {
	t.Helper()
	dir := f.ServiceAccountDir(t)
	return kube.New(f.Server.URL, f.Namespace, filepath.Join(dir, "token"), f.Server.Client())
}

// ServiceAccountDir writes what the kubelet mounts in a pod (token,
// ca.crt, namespace) for the stand-in into a new folder and returns it.
func (f *Fake) ServiceAccountDir(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Server.Certificate().Raw})
	for name, body := range map[string][]byte{"token": []byte(Token + "\n"), "ca.crt": ca, "namespace": []byte(f.Namespace)} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Forbid makes every request answer 403 (true) or be served (false).
func (f *Fake) Forbid(on bool) {
	f.mu.Lock()
	f.forbidden = on
	f.mu.Unlock()
}

// Before sets a function run before each request is handled.
func (f *Fake) Before(fn func(method string)) {
	f.mu.Lock()
	f.before = fn
	f.mu.Unlock()
}

// Requests is how many requests of method were made.
func (f *Fake) Requests(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[method]
}

// Get is the object name as stored, or nil.
func (f *Fake) Get(name string) *kube.ConfigMap {
	f.mu.Lock()
	defer f.mu.Unlock()
	if o := f.objects[name]; o != nil {
		c := *o
		return &c
	}
	return nil
}

// Set writes data to name as another writer would: a new version.
func (f *Fake) Set(name string, data map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.objects[name]
	if o == nil {
		o = &kube.ConfigMap{APIVersion: "v1", Kind: "ConfigMap", Metadata: kube.Meta{Name: name, Namespace: f.Namespace}}
		f.objects[name] = o
	}
	o.Data = data
	o.Metadata.ResourceVersion = f.next()
}

// Delete removes name.
func (f *Fake) Delete(name string) {
	f.mu.Lock()
	delete(f.objects, name)
	f.mu.Unlock()
}

func (f *Fake) next() string {
	f.version++
	return strconv.Itoa(f.version)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests[r.Method]++
	before := f.before
	f.mu.Unlock()
	if before != nil {
		before(r.Method)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+Token {
		status(w, http.StatusUnauthorized, "Unauthorized", "Unauthorized")
		return
	}
	prefix := "/api/v1/namespaces/" + f.Namespace + "/configmaps"
	rest, ok := strings.CutPrefix(r.URL.Path, prefix)
	if !ok {
		status(w, http.StatusNotFound, "NotFound", "the server could not find the requested resource")
		return
	}
	name := strings.TrimPrefix(rest, "/")
	if f.forbidden {
		status(w, http.StatusForbidden, "Forbidden", fmt.Sprintf(`configmaps %q is forbidden: User "system:serviceaccount:%s:hearth" cannot %s resource "configmaps" in API group "" in the namespace %q`,
			name, f.Namespace, strings.ToLower(r.Method), f.Namespace))
		return
	}
	switch {
	case r.Method == http.MethodGet && name != "":
		o := f.objects[name]
		if o == nil {
			status(w, http.StatusNotFound, "NotFound", fmt.Sprintf("configmaps %q not found", name))
			return
		}
		answer(w, http.StatusOK, o)
	case r.Method == http.MethodPost && name == "":
		var in kube.ConfigMap
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Metadata.Name == "" {
			status(w, http.StatusBadRequest, "BadRequest", "a ConfigMap with a name")
			return
		}
		if f.objects[in.Metadata.Name] != nil {
			status(w, http.StatusConflict, "AlreadyExists", fmt.Sprintf("configmaps %q already exists", in.Metadata.Name))
			return
		}
		in.Metadata.Namespace, in.Metadata.ResourceVersion = f.Namespace, f.next()
		f.objects[in.Metadata.Name] = &in
		answer(w, http.StatusCreated, &in)
	case r.Method == http.MethodPatch && name != "":
		if r.Header.Get("Content-Type") != "application/merge-patch+json" {
			status(w, http.StatusUnsupportedMediaType, "UnsupportedMediaType", "only merge patches here")
			return
		}
		o := f.objects[name]
		if o == nil {
			status(w, http.StatusNotFound, "NotFound", fmt.Sprintf("configmaps %q not found", name))
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var p struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Data map[string]*string `json:"data"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			status(w, http.StatusBadRequest, "BadRequest", err.Error())
			return
		}
		if p.Metadata.ResourceVersion != "" && p.Metadata.ResourceVersion != o.Metadata.ResourceVersion {
			status(w, http.StatusConflict, "Conflict", fmt.Sprintf(`Operation cannot be fulfilled on configmaps %q: the object has been modified; please apply your changes to the latest version and try again`, name))
			return
		}
		data := map[string]string{}
		for k, v := range o.Data {
			data[k] = v
		}
		for k, v := range p.Data {
			if v == nil {
				delete(data, k)
			} else {
				data[k] = *v
			}
		}
		o.Data, o.Metadata.ResourceVersion = data, f.next()
		answer(w, http.StatusOK, o)
	default:
		status(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method+" "+r.URL.Path)
	}
}

func answer(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// status answers as the API does when it refuses: a Status object.
func status(w http.ResponseWriter, code int, reason, message string) {
	answer(w, code, map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "reason": reason, "message": message, "code": code})
}
