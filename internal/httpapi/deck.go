package httpapi

// Deck (phase 8) as the web app uses it; internal/deck holds every rule.
// Operations on a board, or on anything on one, are registered with a
// Deck access level (DeckRead, DeckEdit, DeckShare, DeckManage, ...): the
// access middleware finds the board the path names and the person's
// right there before the handler runs (access.go, deckAccess), and the
// handler reads the result with deckGrant. Lists across boards (the
// navigation, Upcoming, search) are the person's own by construction.
// Browser only: the Deck REST API of other Deck apps is not served
// (decisions.md, "how Deck is built").

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"hearth/internal/deck"
	"hearth/internal/fault"
	"hearth/internal/files"
	"hearth/internal/readaudit"
	"hearth/internal/searchpage"
)

// maxDeckImport bounds an import file (Maintainer's three boards export to a
// few hundred KB; a big Deck instance's to some MB).
const maxDeckImport = 20 << 20

func deckActor(p *Principal) deck.Actor {
	name := p.User.DisplayName
	if name == "" {
		name = p.User.Username
	}
	return deck.Actor{ID: p.User.ID, Username: p.User.Username, Name: name, Guest: p.User.Kind == "guest"}
}

type deckBoardPath struct {
	Board int64 `path:"board"`
}
type deckStackPath struct {
	Stack int64 `path:"stack"`
}
type deckCardPath struct {
	Card int64 `path:"card"`
}
type deckLabelPath struct {
	Label int64 `path:"label"`
}
type deckCommentPath struct {
	Comment int64 `path:"comment"`
}
type deckAttachmentPath struct {
	Attachment int64 `path:"attachment"`
}

type deckBoardsOut struct {
	Body struct {
		Boards []deck.Board `json:"boards"`
	}
}
type deckBoardOut struct{ Body deck.Board }
type deckViewOut struct{ Body deck.BoardView }
type deckCardOut struct{ Body deck.Card }
type deckCardsOut struct {
	Body struct {
		Cards []deck.Card `json:"cards"`
		// LeftOff: see MoveCard.
		LeftOff int64 `json:"leftOff,omitempty" doc:"Attachments left off a card moved to another board: who added them cannot open it"`
	}
}
type deckDueOut struct {
	Body struct {
		Cards []deck.DueCard `json:"cards"`
	}
}
type deckStackOut struct{ Body deck.Stack }
type deckStacksOut struct {
	Body struct {
		Stacks []deck.Stack `json:"stacks"`
	}
}
type deckLabelOut struct{ Body deck.Label }
type deckACLOut struct{ Body deck.ACL }
type deckActivityOut struct {
	Body struct {
		Activity []deck.Activity `json:"activity"`
	}
}
type deckCommentsOut struct {
	Body struct {
		Comments []deck.Comment `json:"comments"`
	}
}
type deckCommentOut struct{ Body deck.Comment }
type deckAttachmentsOut struct {
	Body struct {
		Attachments []deck.Attachment `json:"attachments"`
	}
}
type deckAttachmentOut struct{ Body deck.Attachment }

type deckNewBoardIn struct{ Body deck.NewBoard }
type deckBoardEditIn struct {
	Board int64 `path:"board"`
	Body  deck.BoardEdit
}
type deckShareIn struct {
	Board int64 `path:"board"`
	Body  deck.ShareEdit
}
type deckShareEditIn struct {
	Board int64 `path:"board"`
	ACL   int64 `path:"acl"`
	Body  deck.ShareEdit
}
type deckACLPath struct {
	Board int64 `path:"board"`
	ACL   int64 `path:"acl"`
}
type deckLabelIn struct {
	Board int64 `path:"board"`
	Body  deck.LabelEdit
}
type deckLabelEditIn struct {
	Label int64 `path:"label"`
	Body  deck.LabelEdit
}
type deckTitle struct {
	Title string `json:"title" maxLength:"100"`
}
type deckStackNewIn struct {
	Board int64 `path:"board"`
	Body  deckTitle
}
type deckStackEditIn struct {
	Stack int64 `path:"stack"`
	Body  deckTitle
}
type deckStackMoveIn struct {
	Stack int64 `path:"stack"`
	Body  struct {
		After int64 `json:"after" doc:"The stack it goes right after (0: first)"`
	}
}
type deckCardNewIn struct {
	Stack int64 `path:"stack"`
	Body  deck.NewCard
}
type deckCardEditIn struct {
	Card int64 `path:"card"`
	Body deck.CardEdit
}
type deckCardLabelsIn struct {
	Card int64 `path:"card"`
	Body struct {
		Labels []int64 `json:"labels" maxItems:"100"`
	}
}
type deckCardAssigneesIn struct {
	Card int64 `path:"card"`
	Body struct {
		Assignees []deck.Subject `json:"assignees" maxItems:"100"`
	}
}
type deckCardMoveIn struct {
	Card int64 `path:"card"`
	Body deck.Move
}
type deckCommentIn struct {
	Card int64 `path:"card"`
	Body struct {
		Body string `json:"body" maxLength:"10000"`
	}
}
type deckCommentEditIn struct {
	Comment int64 `path:"comment"`
	Body    struct {
		Body string `json:"body" maxLength:"10000"`
	}
}
type deckAttachIn struct {
	Card int64 `path:"card"`
	Body struct {
		Path           string `json:"path" maxLength:"4096" doc:"A file in your Files"`
		ExpectedFileID int64  `json:"expectedFileId,omitempty" minimum:"1" doc:"The file selected in the picker"`
	}
}
type deckUploadIn struct {
	Card int64  `path:"card"`
	Name string `query:"name" maxLength:"255" required:"true"`
	streamBody
}
type deckSaveIn struct {
	Attachment int64 `path:"attachment"`
	Body       struct {
		Folder string `json:"folder" maxLength:"4096" doc:"A folder in your Files"`
	}
}
type deckSaveOut struct{ Body files.Node }
type deckContentIn struct {
	Attachment int64 `path:"attachment"`
	Download   bool  `query:"download"`
}
type deckHistoryIn struct {
	Board  int64 `path:"board"`
	Before int64 `query:"before"`
}
type deckCardHistoryIn struct {
	Card   int64 `path:"card"`
	Before int64 `query:"before"`
}
type deckRangeIn struct {
	From time.Time `query:"from" required:"true"`
	To   time.Time `query:"to" required:"true"`
}
type deckSearchIn struct {
	Q      string `query:"q" maxLength:"200"`
	Limit  int    `query:"limit" minimum:"1" maximum:"50" default:"20"`
	Cursor string `query:"cursor" maxLength:"200" doc:"The next page: the answer's next, as it was"`
}

// deckFoundPage is a page of a search: the boards (first page only) and
// cards, and next for the page after.
type deckFoundPage struct {
	deck.Found
	Next string `json:"next,omitempty"`
}
type deckSearchOut struct{ Body deckFoundPage }
type deckImportIn struct{ streamBody }
type deckImportOut struct{ Body deck.Imported }
type deckCountOut struct {
	Body struct {
		Count int `json:"count"`
	}
}
type deckTrashOut struct{ Body deck.Trash }
type deckCoverIn struct {
	Card int64 `path:"card"`
	Body struct {
		Attachment int64 `json:"attachment" minimum:"0" doc:"A picture attached to the card; 0 takes the cover away"`
	}
}
type deckThumbIn struct {
	Attachment  int64  `path:"attachment"`
	W           int    `query:"w" minimum:"16" maximum:"1024" default:"320" doc:"The picture's longest side in pixels"`
	IfNoneMatch string `header:"If-None-Match"`
}
type deckLinksOut struct{ Body deck.CardLinks }
type deckLinkIn struct {
	Card int64 `path:"card"`
	Body struct {
		Card int64 `json:"card" minimum:"1" doc:"The card to link, on any board you can read"`
	}
}
type deckUnlinkIn struct {
	Card  int64 `path:"card"`
	Other int64 `path:"other"`
}
type deckNotifyIn struct {
	Board int64 `path:"board"`
	Body  struct {
		Notify string `json:"notify" enum:"all,mine,none" doc:"all: everything on the board; mine: mentions, assignments and your cards' due dates; none: nothing"`
	}
}

// registerDeck registers Deck's operations.
func (s *Server) registerDeck() {
	tags := []string{"Deck"}
	reg := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags}
	}
	actor := func(ctx context.Context) deck.Actor { return deckActor(principal(ctx)) }

	// Across boards: the person's own lists.
	register(s, reg("deck-boards", http.MethodGet, "/deck/boards", "Your boards, those shared with you, archived ones and those in the trash"), Browser,
		func(ctx context.Context, _ *struct{}) (*deckBoardsOut, error) {
			list, err := s.deck.Boards(ctx, actor(ctx))
			out := &deckBoardsOut{}
			out.Body.Boards = list
			return out, err
		})
	created := reg("deck-board-create", http.MethodPost, "/deck/boards", "Make a board")
	created.DefaultStatus = 201
	register(s, created, Member,
		func(ctx context.Context, in *deckNewBoardIn) (*deckBoardOut, error) {
			b, err := s.deck.CreateBoard(ctx, actor(ctx), in.Body)
			return &deckBoardOut{Body: b}, err
		})
	register(s, reg("deck-import", http.MethodPost, "/deck/import", "Bring boards in from a Deck export (JSON)"), Member,
		func(ctx context.Context, in *deckImportIn) (*deckImportOut, error) {
			raw, err := io.ReadAll(io.LimitReader(in.body, maxDeckImport+1))
			if err != nil {
				return nil, err
			}
			if len(raw) > maxDeckImport {
				return nil, fault.New(413, "too_large", "The file is larger than 20 MB")
			}
			res, err := s.deck.Import(ctx, actor(ctx), raw)
			return &deckImportOut{Body: res}, err
		})
	register(s, reg("deck-upcoming", http.MethodGet, "/deck/upcoming", "Open cards with a due date assigned to you (or to nobody), soonest first, overdue ones too"), Browser,
		func(ctx context.Context, _ *struct{}) (*deckDueOut, error) {
			now := time.Now()
			list, err := s.deck.Due(ctx, actor(ctx), time.Unix(0, 0), now.AddDate(10, 0, 0), true, 200)
			out := &deckDueOut{}
			out.Body.Cards = list
			return out, err
		})
	register(s, reg("deck-due", http.MethodGet, "/deck/due", "Open cards due between two times on every board you can read (the calendar's Deck cards)"), Browser,
		func(ctx context.Context, in *deckRangeIn) (*deckDueOut, error) {
			if !in.To.After(in.From) || in.To.Sub(in.From) > 400*24*time.Hour {
				return nil, fault.Invalid("bad_range", "from before to, at most 400 days")
			}
			list, err := s.deck.Due(ctx, actor(ctx), in.From, in.To, false, 500)
			out := &deckDueOut{}
			out.Body.Cards = list
			return out, err
		})
	register(s, reg("deck-search", http.MethodGet, "/deck/search", "Boards and cards you can read matching words"), Browser,
		func(ctx context.Context, in *deckSearchIn) (*deckSearchOut, error) {
			at, err := searchpage.At(in.Cursor)
			if err != nil {
				return nil, err
			}
			f, next, more, err := s.deck.SearchPage(ctx, actor(ctx), in.Q, in.Limit, at)
			return &deckSearchOut{Body: deckFoundPage{Found: f, Next: searchpage.Next(next, more)}}, err
		})

	// A board.
	register(s, reg("deck-board", http.MethodGet, "/deck/boards/{board}", "A board with its stacks, cards, labels, sharing and people: everything its screen draws"), DeckRead,
		func(ctx context.Context, _ *deckBoardPath) (*deckViewOut, error) {
			v, err := s.deck.View(ctx, actor(ctx), deckGrant(ctx))
			return &deckViewOut{Body: v}, err
		})
	register(s, reg("deck-board-update", http.MethodPatch, "/deck/boards/{board}", "Rename, recolour, archive or unarchive a board"), DeckManage,
		func(ctx context.Context, in *deckBoardEditIn) (*deckBoardOut, error) {
			b, err := s.deck.UpdateBoard(ctx, actor(ctx), deckGrant(ctx), in.Body)
			return &deckBoardOut{Body: b}, err
		})
	register(s, reg("deck-board-delete", http.MethodDelete, "/deck/boards/{board}", "Put a board in the trash (restore within 30 days)"), DeckManage,
		func(ctx context.Context, _ *deckBoardPath) (*empty, error) {
			return &empty{}, s.deck.DeleteBoard(ctx, actor(ctx), deckGrant(ctx))
		})
	register(s, reg("deck-board-restore", http.MethodPost, "/deck/boards/{board}/restore", "Take a board out of the trash"), DeckRestore,
		func(ctx context.Context, _ *deckBoardPath) (*deckBoardOut, error) {
			b, err := s.deck.RestoreBoard(ctx, actor(ctx), deckGrant(ctx))
			return &deckBoardOut{Body: b}, err
		})
	dup := reg("deck-board-duplicate", http.MethodPost, "/deck/boards/{board}/duplicate", "Copy a board (stacks, cards, labels, the attachments you can open in your Files; not its sharing or comments) as your own")
	dup.DefaultStatus = 201
	register(s, dup, DeckCopy,
		func(ctx context.Context, _ *deckBoardPath) (*deckBoardOut, error) {
			b, err := s.deck.DuplicateBoard(ctx, actor(ctx), deckGrant(ctx))
			return &deckBoardOut{Body: b}, err
		})
	exp := reg("deck-board-export", http.MethodGet, "/deck/boards/{board}/export", "The board in Deck's JSON export format")
	exp.Responses = map[string]*huma.Response{"200": {Description: "The export", Content: map[string]*huma.MediaType{"application/json": {}}}}
	register(s, exp, DeckRead,
		func(ctx context.Context, _ *deckBoardPath) (*huma.StreamResponse, error) {
			raw, name, err := s.deck.ExportFile(ctx, actor(ctx), deckGrant(ctx))
			if err != nil {
				return nil, err
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				hctx.SetHeader("Content-Type", "application/json")
				hctx.SetHeader("Content-Disposition", contentDisposition("attachment", name+".json"))
				hctx.SetHeader("Cache-Control", "private, no-cache")
				hctx.SetStatus(http.StatusOK)
				_, _ = hctx.BodyWriter().Write(raw)
			}}, nil
		})
	register(s, reg("deck-board-archived", http.MethodGet, "/deck/boards/{board}/archived", "A board's archived cards"), DeckRead,
		func(ctx context.Context, _ *deckBoardPath) (*deckCardsOut, error) {
			list, err := s.deck.ArchivedCards(ctx, deckGrant(ctx))
			out := &deckCardsOut{}
			out.Body.Cards = list
			return out, err
		})
	register(s, reg("deck-board-trash", http.MethodGet, "/deck/boards/{board}/trash", "A board's deleted stacks and cards"), DeckRead,
		func(ctx context.Context, _ *deckBoardPath) (*deckTrashOut, error) {
			t, err := s.deck.Deleted(ctx, deckGrant(ctx))
			return &deckTrashOut{Body: t}, err
		})
	register(s, reg("deck-board-activity", http.MethodGet, "/deck/boards/{board}/activity", "A board's history, newest first"), DeckRead,
		func(ctx context.Context, in *deckHistoryIn) (*deckActivityOut, error) {
			list, err := s.deck.History(ctx, deckGrant(ctx), 0, in.Before, 50)
			out := &deckActivityOut{}
			out.Body.Activity = list
			return out, err
		})

	register(s, reg("deck-board-notify", http.MethodPut, "/deck/boards/{board}/notify", "Choose what you are told about a board"), DeckRead,
		func(ctx context.Context, in *deckNotifyIn) (*empty, error) {
			return &empty{}, s.deck.SetNotify(ctx, actor(ctx), deckGrant(ctx), in.Body.Notify)
		})

	// Sharing.
	register(s, reg("deck-share", http.MethodPost, "/deck/boards/{board}/acl", "Share a board with a person, group or team"), DeckShare,
		func(ctx context.Context, in *deckShareIn) (*deckACLOut, error) {
			e, err := s.deck.Share(ctx, actor(ctx), deckGrant(ctx), in.Body)
			return &deckACLOut{Body: e}, err
		})
	register(s, reg("deck-share-update", http.MethodPatch, "/deck/boards/{board}/acl/{acl}", "Change what someone may do on a board"), DeckManage,
		func(ctx context.Context, in *deckShareEditIn) (*empty, error) {
			return &empty{}, s.deck.UpdateShare(ctx, actor(ctx), deckGrant(ctx), in.ACL, in.Body)
		})
	register(s, reg("deck-unshare", http.MethodDelete, "/deck/boards/{board}/acl/{acl}", "Stop sharing a board with someone"), DeckShare,
		func(ctx context.Context, in *deckACLPath) (*empty, error) {
			return &empty{}, s.deck.Unshare(ctx, actor(ctx), deckGrant(ctx), in.ACL)
		})
	register(s, reg("deck-leave", http.MethodDelete, "/deck/boards/{board}/membership", "Leave a board shared with you"), DeckRead,
		func(ctx context.Context, _ *deckBoardPath) (*empty, error) {
			return &empty{}, s.deck.Leave(ctx, actor(ctx), deckGrant(ctx))
		})

	// Labels.
	register(s, reg("deck-label-create", http.MethodPost, "/deck/boards/{board}/labels", "Add a label to a board"), DeckManage,
		func(ctx context.Context, in *deckLabelIn) (*deckLabelOut, error) {
			l, err := s.deck.CreateLabel(ctx, actor(ctx), deckGrant(ctx), in.Body)
			return &deckLabelOut{Body: l}, err
		})
	register(s, reg("deck-label-update", http.MethodPatch, "/deck/labels/{label}", "Rename or recolour a label"), DeckManage,
		func(ctx context.Context, in *deckLabelEditIn) (*deckLabelOut, error) {
			l, err := s.deck.UpdateLabel(ctx, actor(ctx), deckGrant(ctx), in.Label, in.Body)
			return &deckLabelOut{Body: l}, err
		})
	register(s, reg("deck-label-delete", http.MethodDelete, "/deck/labels/{label}", "Delete a label (from every card too)"), DeckManage,
		func(ctx context.Context, in *deckLabelPath) (*empty, error) {
			return &empty{}, s.deck.DeleteLabel(ctx, actor(ctx), deckGrant(ctx), in.Label)
		})

	// Stacks.
	register(s, reg("deck-stack-create", http.MethodPost, "/deck/boards/{board}/stacks", "Add a stack at the end of a board"), DeckManage,
		func(ctx context.Context, in *deckStackNewIn) (*deckStackOut, error) {
			st, err := s.deck.CreateStack(ctx, actor(ctx), deckGrant(ctx), in.Body.Title)
			return &deckStackOut{Body: st}, err
		})
	register(s, reg("deck-stack-update", http.MethodPatch, "/deck/stacks/{stack}", "Rename a stack"), DeckManage,
		func(ctx context.Context, in *deckStackEditIn) (*deckStackOut, error) {
			st, err := s.deck.RenameStack(ctx, actor(ctx), deckGrant(ctx), in.Stack, in.Body.Title)
			return &deckStackOut{Body: st}, err
		})
	register(s, reg("deck-stack-move", http.MethodPost, "/deck/stacks/{stack}/move", "Put a stack right after another"), DeckManage,
		func(ctx context.Context, in *deckStackMoveIn) (*deckStacksOut, error) {
			list, err := s.deck.MoveStack(ctx, actor(ctx), deckGrant(ctx), in.Stack, in.Body.After)
			out := &deckStacksOut{}
			out.Body.Stacks = list
			return out, err
		})
	register(s, reg("deck-stack-delete", http.MethodDelete, "/deck/stacks/{stack}", "Put a stack and its cards in the board's trash"), DeckManage,
		func(ctx context.Context, in *deckStackPath) (*empty, error) {
			return &empty{}, s.deck.DeleteStack(ctx, actor(ctx), deckGrant(ctx), in.Stack)
		})
	register(s, reg("deck-stack-restore", http.MethodPost, "/deck/stacks/{stack}/restore", "Take a stack out of the board's trash"), DeckRestore,
		func(ctx context.Context, in *deckStackPath) (*empty, error) {
			return &empty{}, s.deck.RestoreStack(ctx, actor(ctx), deckGrant(ctx), in.Stack)
		})
	register(s, reg("deck-stack-archive", http.MethodPost, "/deck/stacks/{stack}/archive", "Archive every card of a stack"), DeckEdit,
		func(ctx context.Context, in *deckStackPath) (*deckCountOut, error) {
			n, err := s.deck.ArchiveStackCards(ctx, actor(ctx), deckGrant(ctx), in.Stack)
			out := &deckCountOut{}
			out.Body.Count = n
			return out, err
		})

	// Cards.
	cc := reg("deck-card-create", http.MethodPost, "/deck/stacks/{stack}/cards", "Add a card to a stack")
	cc.DefaultStatus = 201
	register(s, cc, DeckEdit,
		func(ctx context.Context, in *deckCardNewIn) (*deckCardOut, error) {
			c, err := s.deck.CreateCard(ctx, actor(ctx), deckGrant(ctx), in.Stack, in.Body)
			return &deckCardOut{Body: c}, err
		})
	register(s, reg("deck-card", http.MethodGet, "/deck/cards/{card}", "A card"), DeckRead,
		func(ctx context.Context, in *deckCardPath) (*deckCardOut, error) {
			c, err := s.deck.Card(ctx, deckGrant(ctx), in.Card)
			return &deckCardOut{Body: c}, err
		})
	register(s, reg("deck-card-update", http.MethodPatch, "/deck/cards/{card}", "Change a card's title, description, due date, done or archived state"), DeckEdit,
		func(ctx context.Context, in *deckCardEditIn) (*deckCardOut, error) {
			c, err := s.deck.UpdateCard(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body)
			return &deckCardOut{Body: c}, err
		})
	register(s, reg("deck-card-labels", http.MethodPut, "/deck/cards/{card}/labels", "Set a card's labels"), DeckEdit,
		func(ctx context.Context, in *deckCardLabelsIn) (*deckCardOut, error) {
			c, err := s.deck.SetLabels(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body.Labels)
			return &deckCardOut{Body: c}, err
		})
	register(s, reg("deck-card-assignees", http.MethodPut, "/deck/cards/{card}/assignees", "Set who a card is assigned to"), DeckEdit,
		func(ctx context.Context, in *deckCardAssigneesIn) (*deckCardOut, error) {
			c, err := s.deck.SetAssignees(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body.Assignees)
			return &deckCardOut{Body: c}, err
		})
	register(s, reg("deck-card-move", http.MethodPost, "/deck/cards/{card}/move", "Move a card in its stack, to another stack, or to another board's"), DeckEdit,
		func(ctx context.Context, in *deckCardMoveIn) (*deckCardsOut, error) {
			list, left, err := s.deck.MoveCard(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body)
			out := &deckCardsOut{}
			out.Body.LeftOff = left
			out.Body.Cards = list
			return out, err
		})
	register(s, reg("deck-card-delete", http.MethodDelete, "/deck/cards/{card}", "Put a card in the board's trash"), DeckEdit,
		func(ctx context.Context, in *deckCardPath) (*empty, error) {
			return &empty{}, s.deck.DeleteCard(ctx, actor(ctx), deckGrant(ctx), in.Card)
		})
	register(s, reg("deck-card-restore", http.MethodPost, "/deck/cards/{card}/restore", "Take a card out of the board's trash"), DeckRestoreCard,
		func(ctx context.Context, in *deckCardPath) (*deckCardOut, error) {
			c, err := s.deck.RestoreCard(ctx, actor(ctx), deckGrant(ctx), in.Card)
			return &deckCardOut{Body: c}, err
		})
	register(s, reg("deck-card-activity", http.MethodGet, "/deck/cards/{card}/activity", "A card's history, newest first"), DeckRead,
		func(ctx context.Context, in *deckCardHistoryIn) (*deckActivityOut, error) {
			list, err := s.deck.History(ctx, deckGrant(ctx), in.Card, in.Before, 50)
			out := &deckActivityOut{}
			out.Body.Activity = list
			return out, err
		})

	register(s, reg("deck-card-cover", http.MethodPut, "/deck/cards/{card}/cover", "Make a picture attached to a card its cover, or take the cover away"), DeckEdit,
		func(ctx context.Context, in *deckCoverIn) (*deckCardOut, error) {
			c, err := s.deck.SetCover(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body.Attachment)
			return &deckCardOut{Body: c}, err
		})

	// Links between cards, shown on both.
	register(s, reg("deck-card-links", http.MethodGet, "/deck/cards/{card}/links", "The cards linked to a card that you can read"), DeckRead,
		func(ctx context.Context, in *deckCardPath) (*deckLinksOut, error) {
			l, err := s.deck.Links(ctx, actor(ctx), deckGrant(ctx), in.Card)
			return &deckLinksOut{Body: l}, err
		})
	link := reg("deck-card-link", http.MethodPost, "/deck/cards/{card}/links", "Link a card to another card you can read (on any board)")
	link.DefaultStatus = 204
	register(s, link, DeckEdit,
		func(ctx context.Context, in *deckLinkIn) (*empty, error) {
			return &empty{}, s.deck.Link(ctx, actor(ctx), in.Card, in.Body.Card)
		})
	register(s, reg("deck-card-unlink", http.MethodDelete, "/deck/cards/{card}/links/{other}", "Take away the link between two cards"), DeckEdit,
		func(ctx context.Context, in *deckUnlinkIn) (*empty, error) {
			return &empty{}, s.deck.Unlink(ctx, actor(ctx), in.Card, in.Other)
		})

	// Comments: anyone who can read the board may comment, as in Deck;
	// only a comment's author changes it.
	register(s, reg("deck-comments", http.MethodGet, "/deck/cards/{card}/comments", "A card's comments, oldest first"), DeckRead,
		func(ctx context.Context, in *deckCardPath) (*deckCommentsOut, error) {
			list, err := s.deck.Comments(ctx, deckGrant(ctx), in.Card)
			out := &deckCommentsOut{}
			out.Body.Comments = list
			return out, err
		})
	ac := reg("deck-comment-add", http.MethodPost, "/deck/cards/{card}/comments", "Comment on a card (@username mentions tell that person)")
	ac.DefaultStatus = 201
	register(s, ac, DeckRead,
		func(ctx context.Context, in *deckCommentIn) (*deckCommentOut, error) {
			c, err := s.deck.AddComment(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body.Body)
			return &deckCommentOut{Body: c}, err
		})
	register(s, reg("deck-comment-edit", http.MethodPatch, "/deck/comments/{comment}", "Change your comment"), DeckRead,
		func(ctx context.Context, in *deckCommentEditIn) (*empty, error) {
			return &empty{}, s.deck.EditComment(ctx, actor(ctx), deckGrant(ctx), in.Comment, in.Body.Body)
		})
	register(s, reg("deck-comment-delete", http.MethodDelete, "/deck/comments/{comment}", "Delete your comment"), DeckRead,
		func(ctx context.Context, in *deckCommentPath) (*empty, error) {
			return &empty{}, s.deck.DeleteComment(ctx, actor(ctx), deckGrant(ctx), in.Comment)
		})

	// Attachments.
	register(s, reg("deck-attachments", http.MethodGet, "/deck/cards/{card}/attachments", "A card's files"), DeckRead,
		func(ctx context.Context, in *deckCardPath) (*deckAttachmentsOut, error) {
			list, err := s.deck.Attachments(ctx, actor(ctx), deckGrant(ctx), in.Card)
			out := &deckAttachmentsOut{}
			out.Body.Attachments = list
			return out, err
		})
	at := reg("deck-attach", http.MethodPost, "/deck/cards/{card}/attachments", "Attach a file from your Files (it stays where it is)")
	at.DefaultStatus = 201
	register(s, at, DeckEdit,
		func(ctx context.Context, in *deckAttachIn) (*deckAttachmentOut, error) {
			a, err := s.deck.Attach(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Body.Path, in.Body.ExpectedFileID)
			return &deckAttachmentOut{Body: a}, err
		})
	up := reg("deck-upload", http.MethodPut, "/deck/cards/{card}/upload", "Upload a file from the device into your Files (Deck/<board>/) and attach it")
	up.DefaultStatus = 201
	register(s, up, DeckEdit,
		func(ctx context.Context, in *deckUploadIn) (*deckAttachmentOut, error) {
			a, err := s.deck.Upload(ctx, actor(ctx), deckGrant(ctx), in.Card, in.Name, in.body, in.size)
			return &deckAttachmentOut{Body: a}, err
		})
	content := reg("deck-attachment-content", http.MethodGet, "/deck/attachments/{attachment}/content", "An attached file's content")
	content.Responses = map[string]*huma.Response{"200": {Description: "The file", Content: map[string]*huma.MediaType{"application/octet-stream": {}}}}
	register(s, content, DeckRead,
		func(ctx context.Context, in *deckContentIn) (*huma.StreamResponse, error) {
			rc, a, err := s.deck.Open(ctx, deckGrant(ctx), in.Attachment)
			if err != nil {
				return nil, err
			}
			action := readaudit.Opened
			if in.Download {
				action = readaudit.Downloaded
			}
			// Under a policy that marks views (watermark.go).
			m, err := s.markOfReader(ctx, a.Node)
			if err != nil {
				rc.Close()
				return nil, err
			}
			c, ok, err := s.marked(ctx, a.Node, m, "file", a.Mime, a.Sealed, func() (io.ReadCloser, error) { return rc, nil })
			if err != nil || ok {
				rc.Close()
			}
			if err != nil {
				return nil, err
			}
			s.reads.File(ctx, principal(ctx).User.ID, a.ID, a.Name, action)
			if ok {
				return serveMarked(c, dispositionOf(in.Download), markedName(a.Name, a.Mime, c.Type)), nil
			}
			return &huma.StreamResponse{Body: func(hctx huma.Context) {
				defer rc.Close()
				kind := "inline"
				if in.Download {
					kind = "attachment"
				}
				hctx.SetHeader("Content-Type", a.Mime)
				hctx.SetHeader("Content-Disposition", contentDisposition(kind, a.Name))
				hctx.SetHeader("Content-Length", strconv.FormatInt(a.Size, 10))
				// Someone's file: never in a shared cache, never run as a page.
				hctx.SetHeader("Cache-Control", "private, no-cache")
				hctx.SetHeader("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
				hctx.SetStatus(http.StatusOK)
				_, _ = io.Copy(hctx.BodyWriter(), rc)
			}}, nil
		})
	thumb := reg("deck-attachment-preview", http.MethodGet, "/deck/attachments/{attachment}/preview", "An attached picture, small (a card's cover)")
	thumb.Responses = map[string]*huma.Response{"200": {Description: "The picture", Content: map[string]*huma.MediaType{"image/jpeg": {}, "image/png": {}}}}
	register(s, thumb, DeckRead,
		func(ctx context.Context, in *deckThumbIn) (*huma.StreamResponse, error) {
			data, ctype, etag, of, err := s.deck.Thumbnail(ctx, deckGrant(ctx), in.Attachment, in.W)
			if errors.Is(err, files.ErrNoPreview) {
				return nil, fault.New(404, "no_preview", "No preview")
			}
			if err != nil {
				return nil, err
			}
			tag := `"` + etag + "-" + strconv.Itoa(files.PreviewSize(in.W)) + `"`
			m, err := s.markOfReader(ctx, of.Node)
			if err != nil {
				return nil, err
			}
			if m != nil {
				if data, err = s.markedPreview(ctx, of.Node, m, data, ctype, etag, in.W, of.Sealed); err != nil {
					return nil, err
				}
				tag = ""
			}
			return previewResponse(data, ctype, tag, in.IfNoneMatch, "private, no-cache"), nil
		})
	register(s, reg("deck-attachment-save", http.MethodPost, "/deck/attachments/{attachment}/save", "Copy an attached file into a folder of your Files"), DeckRead,
		func(ctx context.Context, in *deckSaveIn) (*deckSaveOut, error) {
			n, err := s.deck.SaveToFiles(ctx, actor(ctx), deckGrant(ctx), in.Attachment, in.Body.Folder)
			return &deckSaveOut{Body: n}, err
		})
	register(s, reg("deck-detach", http.MethodDelete, "/deck/attachments/{attachment}", "Take a file off a card (the file stays in Files)"), DeckEdit,
		func(ctx context.Context, in *deckAttachmentPath) (*empty, error) {
			return &empty{}, s.deck.Detach(ctx, actor(ctx), deckGrant(ctx), in.Attachment)
		})
}
