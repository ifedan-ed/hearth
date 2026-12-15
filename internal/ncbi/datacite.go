package ncbi

import (
	"context"
	"errors"
	"net/url"

	"hearth/internal/csl"
)

// DOI registries. Every DOI is registered with one agency: Crossref holds
// most journal articles, books and chapters; DataCite holds theses, data
// sets, many reports and preprints (arXiv's 10.48550, Zenodo's
// 10.5281). A DOI Crossref does not know is asked of DataCite: that is
// where the rest are, not a second guess at the same record.

// ResolveDOI is a DOI's own record from the registry that holds it, and
// that registry's name ("Crossref" or "DataCite"). ErrNotFound when
// neither knows it; any other error (a registry could not be reached) is
// returned as it is, so the caller can try again later rather than take
// an absent answer for "no such DOI".
func (c *Client) ResolveDOI(ctx context.Context, doi string) (csl.Item, string, error) {
	it, err := c.DOI(ctx, doi)
	if err == nil {
		return it, "Crossref", nil
	}
	if !errors.Is(err, ErrNotFound) {
		return csl.Item{}, "Crossref", err
	}
	it, err = c.DataCiteDOI(ctx, doi)
	return it, "DataCite", err
}

// DataCiteDOI looks a DOI up at DataCite, as CSL-JSON (DataCite's own
// transform). ErrNotFound when DataCite does not know it.
func (c *Client) DataCiteDOI(ctx context.Context, doi string) (csl.Item, error) {
	d := NormalizeDOI(doi)
	if d == "" {
		return csl.Item{}, ErrNotFound
	}
	u := c.cfg.DataCiteURL + "/dois/application/vnd.citationstyles.csl+json/" + url.PathEscape(d)
	body, err := c.get(ctx, call{service: "DataCite", url: u, limiter: c.dcLimit, cacheFor: recordFor})
	if err != nil {
		return csl.Item{}, err
	}
	return registryCSL("DataCite", body)
}
