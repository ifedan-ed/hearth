package nativeapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

// Finding is one thing Check looked at.
type Finding struct {
	// What was looked at, and OK when it is as it should be.
	What string
	OK   bool
	// Problem says what is wrong ("" when OK), Means what people notice.
	Problem string
	Means   string
	// Needed: without it no app can sign in with a passkey here. The rest
	// has a way around it (the page in the browser).
	Needed bool
}

// Check looks at a Hearth from outside, as the phones' systems and the apps
// do, and says whether passkeys work in the apps there (hearth passkeys
// check). c must follow no redirects: Google's and Apple's fetchers follow
// none.
//
// The association files are always asked for on port 443 of the host,
// whatever port the server is on: a passkey belongs to a host name, and
// that is where Google looks for it.
func Check(ctx context.Context, c *http.Client, origin *url.URL) []Finding {
	address := Finding{What: "The address " + origin.String(), Needed: true, Means: "browsers and phones offer no passkeys for this address"}
	switch {
	case net.ParseIP(origin.Hostname()) != nil:
		address.Problem = "it is an IP address; passkeys need a host name"
	case origin.Scheme != "https":
		address.Problem = "it is not https"
	default:
		address.OK = true
	}

	page := Finding{What: "Signing in to the apps in the browser", Needed: true,
		Means: "iPhones, and Android phones without the file below, cannot use passkeys in the apps"}
	at := origin.Scheme + "://" + origin.Host + "/api/v1/apps/native"
	if body, problem := fetchJSON(ctx, c, at); problem != "" {
		page.Problem = at + ": " + problem
	} else {
		var info struct {
			WebSignin *struct{} `json:"webSignin"`
		}
		if json.Unmarshal(body, &info) != nil || info.WebSignin == nil {
			page.Problem = at + ": the answer is not this version of Hearth's"
		} else {
			page.OK = true
		}
	}

	return []Finding{address, page,
		associationFile(ctx, c, origin, "assetlinks.json", AssetLinks(),
			"on Android the apps ask for the passkey on Hearth's page in the browser instead of in the app"),
		associationFile(ctx, c, origin, "apple-app-site-association", AppleAppSiteAssociation(),
			"nothing on other people's servers: Apple reads it only for the addresses built into the apps"),
	}
}

// associationFile holds what a host serves to what this Hearth would.
func associationFile(ctx context.Context, c *http.Client, origin *url.URL, name string, want []byte, means string) Finding {
	host := origin.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	at := "https://" + host + "/.well-known/" + name
	f := Finding{What: at, Means: means}
	body, problem := fetchJSON(ctx, c, at)
	if problem != "" {
		f.Problem = problem
		return f
	}
	var a, b any
	if json.Unmarshal(body, &a) != nil || json.Unmarshal(want, &b) != nil || !reflect.DeepEqual(a, b) {
		f.Problem = "something other than Hearth answers it (a reverse proxy's own file, or an older Hearth)"
		return f
	}
	f.OK = true
	return f
}

// fetchJSON reads a JSON answer; problem says why there is none.
func fetchJSON(ctx context.Context, c *http.Client, at string) (body []byte, problem string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, err.Error()
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, err.Error()
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode >= 300 && res.StatusCode < 400:
		return nil, "it redirects to " + res.Header.Get("Location") + "; it must answer itself"
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Sprintf("it answers %d", res.StatusCode)
	}
	if kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type")); kind != "application/json" {
		return nil, fmt.Sprintf("its type is %q, not application/json", kind)
	}
	if body, err = io.ReadAll(io.LimitReader(res.Body, 1<<20)); err != nil {
		return nil, err.Error()
	}
	return body, ""
}
