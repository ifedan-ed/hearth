package httpapi

// References (phase 7) as the web app and the editor's tab use it;
// internal/references holds every rule. Operations on a library, or on a
// record, collection, note or linked file inside one, are registered with
// a References access level (RefRead, RefEdit, RefDelete): the access
// middleware finds the library and the person's right there before the
// handler runs (access.go, refAccess). Searches across libraries and
// PubMed are the person's own by construction.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/fault"
	"hearth/internal/ncbi"
	"hearth/internal/references"
	"hearth/internal/searchpage"
)

func refActor(p *Principal) references.Actor {
	return references.Actor{ID: p.User.ID, Username: p.User.Username, Guest: p.User.Kind == "guest"}
}

type refLibraryPath struct {
	Library int64 `path:"library"`
}
type refItemPath struct {
	Item int64 `path:"item"`
}
type refCollectionPath struct {
	Collection int64 `path:"collection"`
}
type refNotePath struct {
	Note int64 `path:"note"`
}
type refFilePath struct {
	File int64 `path:"file"`
}

type refLibrariesOut struct {
	Body struct {
		Libraries []references.Library `json:"libraries"`
	}
}

// RefLibraryView is what the library screen's navigation draws.
type RefLibraryView struct {
	Collections []references.Collection `json:"collections"`
	Tags        []references.Tag        `json:"tags"`
	// Can: what the person may do here (read, edit, delete).
	Can string `json:"can" enum:"read,edit,delete"`
}
type refViewOut struct{ Body RefLibraryView }

type refTreeOut struct {
	Body struct {
		Libraries []references.TreeLibrary `json:"libraries"`
	}
}
type refPageIn struct {
	Library    int64  `path:"library"`
	Collection int64  `query:"collection" minimum:"0" doc:"Records in this collection and its subcollections"`
	Unfiled    bool   `query:"unfiled" doc:"Records in no collection"`
	Q          string `query:"q" maxLength:"500" doc:"Words, phrases, a DOI or a PMID"`
	Quick      bool   `query:"quick" doc:"Look for words in titles, creators and years only"`
	Limit      int    `query:"limit" minimum:"1" maximum:"100" default:"50"`
	Offset     int    `query:"offset" minimum:"0" maximum:"2147483647"`
}
type refPageOut struct{ Body references.Page }

type refListIn struct {
	Library     int64  `path:"library"`
	Collection  int64  `query:"collection" doc:"Only this collection's records"`
	Collections string `query:"collections" maxLength:"20000" doc:"Only the records in any of these collections (comma-separated ids)"`
	Deep        bool   `query:"deep" doc:"With the records of the collections under them"`
	Unfiled     bool   `query:"unfiled" doc:"Only the records in no collection"`
	Trash       bool   `query:"trash" doc:"The library's trash instead"`
	Q           string `query:"q" maxLength:"500" doc:"Words, \"phrases\", a DOI or a PMID"`
	Quick       bool   `query:"quick" doc:"Look for the words in titles, creators and years only"`
}
type refListOut struct {
	Body struct {
		Items []references.Row `json:"items"`
	}
}
type refRecordOut struct{ Body references.Record }
type refCreateIn struct {
	Library int64 `path:"library"`
	Body    references.NewRecord
}
type refUpdateIn struct {
	Item int64 `path:"item"`
	Body references.Change
}
type refBatchIn struct {
	Library int64 `path:"library"`
	Body    references.Batch
}
type refIDsIn struct {
	Library int64 `path:"library"`
	Body    struct {
		IDs []int64 `json:"ids" minItems:"1" maxItems:"20000"`
	}
}
type refCountOut struct {
	Body struct {
		Count int64 `json:"count"`
	}
}
type refDuplicatesIn struct {
	Library    int64 `path:"library"`
	Collection int64 `query:"collection" doc:"Only groups with two records or more in this collection"`
	Deep       bool  `query:"deep" doc:"With the collections under it"`
}
type refDuplicatesOut struct {
	Body struct {
		Groups []references.DuplicateGroup `json:"groups"`
	}
}
type refImportIn struct {
	Library    int64  `path:"library"`
	Name       string `query:"name" maxLength:"255" required:"true" doc:"The file's name (its extension helps tell the format)"`
	Collection int64  `query:"collection"`
	Copies     bool   `query:"copies" doc:"Import records already in the library as copies (to merge later) instead of using the library's"`
	streamBody
}
type refImportOut struct{ Body references.Imported }
type refIdentifiersIn struct {
	Library int64 `path:"library"`
	Body    struct {
		Text       string `json:"text" maxLength:"100000" doc:"PMIDs, PMCIDs and DOIs, separated by lines, spaces or commas"`
		Collection int64  `json:"collection,omitempty"`
	}
}
type refPubMedAddIn struct {
	Library int64 `path:"library"`
	Cite    bool  `query:"cite" doc:"Also return the saved records for citing in a document"`
	Body    struct {
		PMIDs      []string `json:"pmids" minItems:"1" maxItems:"200"`
		Collection int64    `json:"collection,omitempty"`
	}
}
type refPubMedAddOut struct {
	Body struct {
		Papers  []references.AddedPaper       `json:"papers"`
		Records map[string]references.Citable `json:"records,omitempty" doc:"On request, readable citations keyed by record id. If omitted, use Resolve to read them."`
	}
}
type refMergeIDsIn struct {
	Library int64 `path:"library"`
	Body    struct {
		IDs []int64 `json:"ids" minItems:"2" maxItems:"50"`
		// Keep: the record to keep (0: the fullest).
		Keep int64 `json:"keep,omitempty"`
	}
}
type refMergePlanOut struct{ Body references.MergePlan }
type refMergeIn struct {
	Library int64 `path:"library"`
	Body    references.MergeRequest
}
type refDistinctIn struct {
	Library int64 `path:"library"`
	Body    struct {
		IDs []int64 `json:"ids" minItems:"2" maxItems:"50"`
		// Undo takes back an earlier Not duplicates.
		Undo bool `json:"undo,omitempty"`
	}
}
type refAbstractsIn struct {
	PMIDs string `query:"pmids" maxLength:"2000" required:"true" doc:"Comma-separated PMIDs (at most 100)"`
}
type refAbstractsOut struct {
	Body struct {
		Abstracts map[string]string `json:"abstracts"`
	}
}
type refExportIn struct {
	Library    int64  `path:"library"`
	Format     string `query:"format" enum:"ris,bibtex,biblatex,csljson,endnotexml,zoterordf" required:"true"`
	Collection int64  `query:"collection"`
	IDs        string `query:"ids" maxLength:"200000" doc:"Comma-separated record ids (none: the collection, or the whole library)"`
}
type refCollectionIn struct {
	Library int64 `path:"library"`
	Body    references.CollectionEdit
}
type refCollectionEditIn struct {
	Collection int64 `path:"collection"`
	Body       references.CollectionEdit
}
type refCollectionOut struct{ Body references.Collection }
type refNoteBody struct {
	Body string `json:"body" maxLength:"200000"`
}
type refItemNoteIn struct {
	Item int64 `path:"item"`
	Body refNoteBody
}
type refCollectionNoteIn struct {
	Collection int64 `path:"collection"`
	Body       refNoteBody
}
type refNoteEditIn struct {
	Note int64 `path:"note"`
	Body refNoteBody
}
type refNoteOut struct{ Body references.Note }
type refNotesOut struct {
	Body struct {
		Notes []references.Note `json:"notes"`
	}
}
type refLinkIn struct {
	Item int64 `path:"item"`
	Body struct {
		Path string `json:"path" maxLength:"4096" doc:"A file in your Files"`
	}
}
type refLinkOut struct{ Body references.LinkedFile }
type refSearchIn struct {
	Q      string `query:"q" maxLength:"500"`
	Quick  bool   `query:"quick" doc:"Look for the words in titles, creators and years only"`
	Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The next page: the answer's next, as it was"`
}
type refSearchOut struct {
	Body struct {
		Items []references.Found `json:"items"`
		// Next asks for the page after this one (absent: the last).
		Next string `json:"next,omitempty"`
	}
}
type refPubMedIn struct {
	Q      string `query:"q" maxLength:"2000" required:"true"`
	From   int    `query:"from" minimum:"0" maximum:"3000" doc:"First year"`
	To     int    `query:"to" minimum:"0" maximum:"3000" doc:"Last year"`
	Types  string `query:"types" maxLength:"500" doc:"Publication types, comma-separated (Review, Systematic Review, Meta-Analysis, Randomized Controlled Trial, ...)"`
	Free   bool   `query:"free" doc:"Only papers with a free full text"`
	Sort   string `query:"sort" enum:"relevance,date" default:"relevance"`
	Offset int    `query:"offset" minimum:"0" maximum:"9800"`
	Limit  int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
}
type refPubMedOut struct{ Body references.PubMedResults }
type refSettingsOut struct{ Body references.Settings }
type refSettingsIn struct{ Body references.SettingsChange }
type refResolveIn struct {
	Body struct {
		IDs  []int64  `json:"ids,omitempty" maxItems:"1000"`
		URIs []string `json:"uris,omitempty" maxItems:"1000"`
	}
}
type refResolveOut struct {
	Body struct {
		Records map[string]references.Citable `json:"records"`
	}
}

// maxRefImport bounds an import upload (references.MaxImport).
const maxRefImport = references.MaxImport

// registerReferences registers References' operations.
func (s *Server) registerReferences() {
	tags := []string{"References"}
	reg := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	actor := func(ctx context.Context) references.Actor { return refActor(principal(ctx)) }

	register(s, reg("references-libraries", http.MethodGet, "/references/libraries", "Your own library and your teams' libraries"), Browser,
		func(ctx context.Context, _ *struct{}) (*refLibrariesOut, error) {
			list, err := s.refs.Libraries(ctx, actor(ctx))
			out := &refLibrariesOut{}
			out.Body.Libraries = list
			return out, err
		})
	register(s, reg("references-tree", http.MethodGet, "/references/tree", "Your readable libraries and their collections for choosing citations"), Browser,
		func(ctx context.Context, _ *struct{}) (*refTreeOut, error) {
			list, err := s.refs.Tree(ctx, actor(ctx))
			out := &refTreeOut{}
			out.Body.Libraries = list
			return out, err
		})
	register(s, reg("references-page", http.MethodGet, "/references/libraries/{library}/page", "A page of a library's references for choosing citations, newest first"), RefRead,
		func(ctx context.Context, in *refPageIn) (*refPageOut, error) {
			result, err := s.refs.Page(ctx, refGrant(ctx), references.PageQuery{
				Collection: in.Collection, Unfiled: in.Unfiled, Words: in.Q, Quick: in.Quick,
				Limit: int32(in.Limit), Offset: int32(in.Offset),
			})
			return &refPageOut{Body: result}, err
		})
	register(s, reg("references-search", http.MethodGet, "/references/search", "Records matching words in all your libraries, best first"), Browser,
		func(ctx context.Context, in *refSearchIn) (*refSearchOut, error) {
			at, err := searchpage.At(in.Cursor)
			if err != nil {
				return nil, err
			}
			list, next, more, err := s.refs.SearchPage(ctx, actor(ctx), in.Q, in.Quick, in.Limit, at)
			out := &refSearchOut{}
			out.Body.Items, out.Body.Next = list, searchpage.Next(next, more)
			return out, err
		})
	register(s, reg("references-pubmed", http.MethodGet, "/references/pubmed", "Search PubMed; papers already in your libraries are marked"), Browser,
		func(ctx context.Context, in *refPubMedIn) (*refPubMedOut, error) {
			q := ncbi.Query{Terms: in.Q, FromYear: in.From, ToYear: in.To, FreeFullText: in.Free, Sort: in.Sort, Offset: in.Offset, Limit: in.Limit}
			for _, t := range strings.Split(in.Types, ",") {
				if t = strings.TrimSpace(t); t != "" {
					q.Types = append(q.Types, t)
				}
			}
			r, err := s.refs.PubMed(ctx, actor(ctx), q)
			return &refPubMedOut{Body: r}, refLitErr(err)
		})

	register(s, reg("references-pubmed-abstracts", http.MethodGet, "/references/pubmed/abstracts", "The abstracts of a page of PubMed results, by PMID"), Browser,
		func(ctx context.Context, in *refAbstractsIn) (*refAbstractsOut, error) {
			m, err := s.refs.PubMedAbstracts(ctx, actor(ctx), strings.Split(in.PMIDs, ","))
			out := &refAbstractsOut{}
			out.Body.Abstracts = m
			return out, refLitErr(err)
		})

	register(s, reg("references-settings", http.MethodGet, "/me/references", "Your References settings (whether your own NCBI key is set, never the key)"), Member,
		func(ctx context.Context, _ *struct{}) (*refSettingsOut, error) {
			st, err := s.refs.Settings(ctx, actor(ctx))
			return &refSettingsOut{Body: st}, err
		})
	register(s, reg("references-settings-set", http.MethodPut, "/me/references", "Set or remove your own NCBI API key (checked with NCBI first)"), Member,
		func(ctx context.Context, in *refSettingsIn) (*refSettingsOut, error) {
			st, err := s.refs.SetSettings(ctx, actor(ctx), in.Body)
			return &refSettingsOut{Body: st}, err
		})
	register(s, reg("references-resolve", http.MethodPost, "/references/resolve", "Records you can read, by id or by the item URIs citations in documents carry"), Browser,
		func(ctx context.Context, in *refResolveIn) (*refResolveOut, error) {
			m, err := s.refs.Resolve(ctx, actor(ctx), in.Body.IDs, in.Body.URIs)
			out := &refResolveOut{}
			out.Body.Records = m
			return out, err
		})

	// A library.
	register(s, reg("references-library", http.MethodGet, "/references/libraries/{library}", "A library's collections and tags, and what you may do there"), RefRead,
		func(ctx context.Context, _ *refLibraryPath) (*refViewOut, error) {
			g := refGrant(ctx)
			cols, err := s.refs.Collections(ctx, g)
			if err != nil {
				return nil, err
			}
			tg, err := s.refs.Tags(ctx, g)
			if err != nil {
				return nil, err
			}
			can := map[references.Need]string{references.NeedRead: "read", references.NeedEdit: "edit", references.NeedDelete: "delete"}[g.Right]
			return &refViewOut{Body: RefLibraryView{Collections: cols, Tags: tg, Can: can}}, nil
		})
	register(s, reg("references-items", http.MethodGet, "/references/libraries/{library}/items", "A library's records as its list shows them (or a collection's, the trash's, or those matching words)"), RefRead,
		func(ctx context.Context, in *refListIn) (*refListOut, error) {
			lq := references.ListQuery{Collections: parseIDs(in.Collections), Deep: in.Deep, Unfiled: in.Unfiled, Trash: in.Trash, Words: in.Q, Quick: in.Quick}
			if in.Collection > 0 {
				lq.Collections = append(lq.Collections, in.Collection)
			}
			list, err := s.refs.List(ctx, refGrant(ctx), lq)
			out := &refListOut{}
			out.Body.Items = list
			return out, err
		})
	created := reg("references-item-create", http.MethodPost, "/references/libraries/{library}/items", "Add a record")
	created.DefaultStatus = 201
	register(s, created, RefEdit,
		func(ctx context.Context, in *refCreateIn) (*refRecordOut, error) {
			r, err := s.refs.Create(ctx, actor(ctx), refGrant(ctx), in.Body)
			return &refRecordOut{Body: r}, err
		})
	register(s, reg("references-batch", http.MethodPost, "/references/libraries/{library}/batch", "Put records in or out of a collection, or add and remove tags, at once"), RefEdit,
		func(ctx context.Context, in *refBatchIn) (*empty, error) {
			return &empty{}, s.refs.Apply(ctx, refGrant(ctx), in.Body)
		})
	register(s, reg("references-trash", http.MethodPost, "/references/libraries/{library}/trash", "Move records to the library's trash"), RefDelete,
		func(ctx context.Context, in *refIDsIn) (*empty, error) {
			return &empty{}, s.refs.Trash(ctx, refGrant(ctx), in.Body.IDs)
		})
	register(s, reg("references-restore", http.MethodPost, "/references/libraries/{library}/restore", "Take records out of the trash"), RefEdit,
		func(ctx context.Context, in *refIDsIn) (*empty, error) {
			return &empty{}, s.refs.Restore(ctx, refGrant(ctx), in.Body.IDs)
		})
	register(s, reg("references-empty-trash", http.MethodDelete, "/references/libraries/{library}/trash", "Delete the trash's records for good (their files stay in Files)"), RefDelete,
		func(ctx context.Context, _ *refLibraryPath) (*refCountOut, error) {
			n, err := s.refs.EmptyTrash(ctx, refGrant(ctx))
			out := &refCountOut{}
			out.Body.Count = n
			return out, err
		})
	register(s, reg("references-duplicates", http.MethodGet, "/references/libraries/{library}/duplicates",
		"Records that are the same paper (by DOI, PMID, ISBN, or title, year and first author), then those that may be, with their rows"), RefRead,
		func(ctx context.Context, in *refDuplicatesIn) (*refDuplicatesOut, error) {
			dq := references.DuplicateQuery{Deep: in.Deep}
			if in.Collection > 0 {
				dq.Collections = []int64{in.Collection}
			}
			g, err := s.refs.Duplicates(ctx, refGrant(ctx), dq)
			out := &refDuplicatesOut{}
			out.Body.Groups = g
			return out, err
		})
	register(s, reg("references-import", http.MethodPost, "/references/libraries/{library}/import",
		"Import a reference file: RIS, BibTeX, BibLaTeX, CSL JSON, Zotero RDF, EndNote XML, Refer (.enw), PubMed XML, MEDLINE, Web of Science or CSV, or a .zip of an export with its files"), RefEdit,
		func(ctx context.Context, in *refImportIn) (*refImportOut, error) {
			raw, err := io.ReadAll(io.LimitReader(in.body, maxRefImport+1))
			if err != nil {
				return nil, err
			}
			if len(raw) > maxRefImport {
				return nil, fault.New(413, "too_large", "The file is larger than 50 MB")
			}
			r, err := s.refs.ImportFile(ctx, actor(ctx), refGrant(ctx), in.Name, raw, references.ImportOptions{Collection: in.Collection, Copies: in.Copies})
			return &refImportOut{Body: r}, err
		})
	register(s, reg("references-identifiers", http.MethodPost, "/references/libraries/{library}/identifiers", "Add papers by pasted PMIDs, PMCIDs and DOIs (looked up at PubMed and Crossref)"), RefEdit,
		func(ctx context.Context, in *refIdentifiersIn) (*refImportOut, error) {
			r, err := s.refs.ImportIDs(ctx, actor(ctx), refGrant(ctx), in.Body.Text, in.Body.Collection)
			return &refImportOut{Body: r}, refLitErr(err)
		})
	register(s, reg("references-pubmed-add", http.MethodPost, "/references/libraries/{library}/pubmed", "Add PubMed papers (full records) and name each one's record, new or already there"), RefEdit,
		func(ctx context.Context, in *refPubMedAddIn) (*refPubMedAddOut, error) {
			a := actor(ctx)
			p, err := s.refs.AddFromPubMed(ctx, a, refGrant(ctx), in.Body.PMIDs, in.Body.Collection)
			out := &refPubMedAddOut{}
			out.Body.Papers = p
			if err == nil && in.Cite && len(p) > 0 {
				// Existing records may have been edited. Read what was saved,
				// checking current membership again after the external lookup.
				// The addition is committed. A failed read must leave it a success
				// so the picker can retry only the read.
				ids := make([]int64, len(p))
				for i, paper := range p {
					ids[i] = paper.ID
				}
				records, readErr := s.refs.Resolve(ctx, a, ids, nil)
				if readErr == nil {
					out.Body.Records = records
				}
			}
			return out, refLitErr(err)
		})
	exp := reg("references-export", http.MethodGet, "/references/libraries/{library}/export", "Records as a file: RIS, BibTeX, BibLaTeX, CSL JSON, EndNote XML or Zotero RDF")
	exp.Responses = map[string]*huma.Response{"200": {Description: "The file", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}
	register(s, exp, RefRead,
		func(ctx context.Context, in *refExportIn) (*huma.StreamResponse, error) {
			sc := references.ExportScope{Collection: in.Collection, IDs: parseIDs(in.IDs)}
			raw, ef, err := s.refs.Export(ctx, refGrant(ctx), in.Format, sc)
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", ef.Mime+"; charset=utf-8")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", "references"+ef.Ext))
				hctx.SetHeader("Cache-Control", "private, no-cache")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(raw)
			}}, nil
		})

	// Merging duplicates.
	register(s, reg("references-merge-plan", http.MethodPost, "/references/libraries/{library}/merge/plan",
		"What merging these records would do: the one kept, and for each field they disagree on the values with the best picked"), RefRead,
		func(ctx context.Context, in *refMergeIDsIn) (*refMergePlanOut, error) {
			p, err := s.refs.PlanMerge(ctx, actor(ctx), refGrant(ctx), in.Body.IDs, in.Body.Keep)
			return &refMergePlanOut{Body: p}, err
		})
	register(s, reg("references-merge", http.MethodPost, "/references/libraries/{library}/merge",
		"Merge records into one (the others go to the trash, and citations of them find the kept one)"), RefDelete,
		func(ctx context.Context, in *refMergeIn) (*refRecordOut, error) {
			r, err := s.refs.Merge(ctx, actor(ctx), refGrant(ctx), in.Body)
			return &refRecordOut{Body: r}, err
		})
	register(s, reg("references-distinct", http.MethodPost, "/references/libraries/{library}/distinct",
		"Say records are not duplicates (or take that back), so they are not grouped again"), RefEdit,
		func(ctx context.Context, in *refDistinctIn) (*empty, error) {
			return &empty{}, s.refs.MarkDistinct(ctx, refGrant(ctx), in.Body.IDs, in.Body.Undo)
		})

	// Collections.
	mk := reg("references-collection-create", http.MethodPost, "/references/libraries/{library}/collections", "Make a collection")
	mk.DefaultStatus = 201
	register(s, mk, RefEdit,
		func(ctx context.Context, in *refCollectionIn) (*refCollectionOut, error) {
			c, err := s.refs.CreateCollection(ctx, refGrant(ctx), in.Body)
			return &refCollectionOut{Body: c}, err
		})
	register(s, reg("references-collection-update", http.MethodPatch, "/references/collections/{collection}", "Rename or move a collection"), RefEdit,
		func(ctx context.Context, in *refCollectionEditIn) (*empty, error) {
			return &empty{}, s.refs.UpdateCollection(ctx, refGrant(ctx), in.Collection, in.Body)
		})
	register(s, reg("references-collection-delete", http.MethodDelete, "/references/collections/{collection}", "Delete a collection and those under it (their records stay in the library)"), RefDelete,
		func(ctx context.Context, in *refCollectionPath) (*empty, error) {
			return &empty{}, s.refs.DeleteCollection(ctx, in.Collection)
		})
	register(s, reg("references-collection-notes", http.MethodGet, "/references/collections/{collection}/notes", "A collection's own notes (a project's notes)"), RefRead,
		func(ctx context.Context, in *refCollectionPath) (*refNotesOut, error) {
			n, err := s.refs.CollectionNotes(ctx, in.Collection)
			out := &refNotesOut{}
			out.Body.Notes = n
			return out, err
		})
	cn := reg("references-collection-note-create", http.MethodPost, "/references/collections/{collection}/notes", "Add a note to a collection")
	cn.DefaultStatus = 201
	register(s, cn, RefEdit,
		func(ctx context.Context, in *refCollectionNoteIn) (*refNoteOut, error) {
			n, err := s.refs.AddNote(ctx, actor(ctx), refGrant(ctx), 0, in.Collection, in.Body.Body)
			return &refNoteOut{Body: n}, err
		})

	// A record.
	register(s, reg("references-item", http.MethodGet, "/references/items/{item}", "A record in full: its citation data, tags, collections, notes and files"), RefRead,
		func(ctx context.Context, in *refItemPath) (*refRecordOut, error) {
			r, err := s.refs.Get(ctx, actor(ctx), refGrant(ctx), in.Item)
			return &refRecordOut{Body: r}, err
		})
	register(s, reg("references-item-update", http.MethodPatch, "/references/items/{item}", "Change a record's citation data or tags"), RefEdit,
		func(ctx context.Context, in *refUpdateIn) (*refRecordOut, error) {
			r, err := s.refs.Update(ctx, actor(ctx), refGrant(ctx), in.Item, in.Body)
			return &refRecordOut{Body: r}, err
		})
	inote := reg("references-item-note-create", http.MethodPost, "/references/items/{item}/notes", "Add a note to a record")
	inote.DefaultStatus = 201
	register(s, inote, RefEdit,
		func(ctx context.Context, in *refItemNoteIn) (*refNoteOut, error) {
			n, err := s.refs.AddNote(ctx, actor(ctx), refGrant(ctx), in.Item, 0, in.Body.Body)
			return &refNoteOut{Body: n}, err
		})
	link := reg("references-item-file-link", http.MethodPost, "/references/items/{item}/files", "Link a file from your Files (its PDF) to a record")
	link.DefaultStatus = 201
	register(s, link, RefEdit,
		func(ctx context.Context, in *refLinkIn) (*refLinkOut, error) {
			f, err := s.refs.LinkFile(ctx, actor(ctx), refGrant(ctx), in.Item, in.Body.Path)
			return &refLinkOut{Body: f}, err
		})
	register(s, reg("references-note-update", http.MethodPatch, "/references/notes/{note}", "Change a note"), RefEdit,
		func(ctx context.Context, in *refNoteEditIn) (*refNoteOut, error) {
			n, err := s.refs.EditNote(ctx, in.Note, in.Body.Body)
			return &refNoteOut{Body: n}, err
		})
	register(s, reg("references-note-delete", http.MethodDelete, "/references/notes/{note}", "Delete a note"), RefEdit,
		func(ctx context.Context, in *refNotePath) (*empty, error) {
			return &empty{}, s.refs.DeleteNote(ctx, in.Note)
		})
	register(s, reg("references-file-unlink", http.MethodDelete, "/references/files/{file}", "Unlink a file from its record (the file stays in Files)"), RefEdit,
		func(ctx context.Context, in *refFilePath) (*empty, error) {
			return &empty{}, s.refs.UnlinkFile(ctx, in.File)
		})
}

// parseIDs reads comma-separated ids, leaving out what is not one.
func parseIDs(list string) []int64 {
	var out []int64
	for _, v := range strings.Split(list, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out
}

// refLitErr turns a literature service's failure into an answer the
// person can act on: busy (try later) or unavailable, never a 500.
func refLitErr(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.As(err); ok {
		return err
	}
	var ne *ncbi.Error
	switch {
	case errors.Is(err, ncbi.ErrPersonalKey):
		return fault.New(422, "references_ncbi_key_refused", "NCBI refused your API key. Replace or remove it in Settings, References.")
	case errors.Is(err, ncbi.ErrBusy):
		return fault.New(503, "references_busy", "PubMed is busy; try again in a minute")
	case errors.As(err, &ne):
		return fault.New(502, "references_service", ne.Error())
	}
	return err
}
