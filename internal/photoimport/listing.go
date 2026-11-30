package photoimport

import "hearth/internal/importkit"

// listing fills the report with what could be copied (nothing chosen):
// the photos and the videos with their sizes; what is never copied is in
// Left already.
func (r *run) listing(ls Listing) {
	var ph, vi importkit.Listed
	ph.Kind, ph.Name = "photos", "photos (with their Live Photo videos counted as videos)"
	vi.Kind, vi.Name = "videos", "videos"
	for _, a := range ls.Assets {
		l := &ph
		if a.Video {
			l = &vi
		}
		l.Items++
		l.Bytes += a.Size
	}
	r.rep.Available = append(r.rep.Available, ph, vi)
}
