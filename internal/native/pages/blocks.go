package pages

import (
	"fmt"
	"strings"

	"github.com/amir-saatchi/jenab/internal/native/kit"
	"github.com/amir-saatchi/jenab/internal/native/state"
	"github.com/amir-saatchi/jenab/internal/view"
)

// Block is one block of an open page, as its component gets it.
type Block struct {
	C      *kit.Context
	Screen *Screen
	Page   *state.OpenPage
	// Spec is the block as the page has it; Place where it is
	// (viewrun.Places).
	Spec  view.Block
	Place string
	// Data is a view block's data, for a data component (view.Data);
	// nil for a page block.
	Data *state.PageBlock
}

// Component draws a block: a page block's (view.PageBlock), or a view
// block's data by its view's type (view.Data). It is what the unit's
// Component slot holds.
type Component func(b Block)

// Register puts the components of the built-in units in reg's slots: the
// page blocks view, heading, text, card, filter, button and image, and
// the data blocks table, chart, stat and form. A type reg doesn't have is
// an error.
func Register(reg *view.Registry) error {
	for typ, c := range map[string]Component{
		"view": viewBlock, "heading": headingBlock, "text": textBlock, "card": cardBlock,
		"filter": filterBlock, "button": buttonBlock, "image": imageBlock,
	} {
		if err := reg.SetComponent(view.PageBlock, typ, c); err != nil {
			return err
		}
	}
	for typ, c := range map[string]Component{"table": tableBlock, "chart": chartBlock, "stat": statBlock, "form": formBlock} {
		if err := reg.SetComponent(view.Data, typ, c); err != nil {
			return err
		}
	}
	return nil
}

func init() {
	if err := Register(view.Default); err != nil {
		panic(err)
	}
}

// viewBlock is a saved view's block: a frame named by the view's title,
// loading until its first answer, its error with the reasons a saved view
// no longer validates, or its data drawn by the component of its view's
// type.
func viewBlock(b Block) {
	c, s := b.C, b.Screen
	d := b.Page.Blocks[b.Place]
	if d == nil {
		return
	}
	title := d.View
	if d.Block != nil && d.Block.Title != "" {
		title = d.Block.Title
	}
	kit.BlockFrame(c, title, d.Refreshing, func() {
		switch {
		case d.Loading || d.Block == nil:
			kit.BlockBody(c, title, kit.BlockState{Loading: true}, nil)
		case d.Block.Error != "":
			kit.BlockBody(c, title, kit.BlockState{Error: blockError(d.Block.Error, d.Block.Issues)}, nil)
		default:
			s.ownFilters(c, b.Page, d)
			comp, _ := s.reg.Component(view.Data, d.Block.Type).(Component)
			if comp == nil {
				kit.BlockBody(c, title, kit.BlockState{Error: fmt.Sprintf("No component draws %s views.", d.Block.Type)}, nil)
				return
			}
			b.Data = d
			comp(b)
		}
	})
}

// blockError is a block's error with the reasons a saved view no longer
// validates, one a line.
func blockError(err string, issues []string) string {
	if len(issues) == 0 {
		return err
	}
	return err + "\n• " + strings.Join(issues, "\n• ")
}

// ownFilters are a block's own filters, those the page's don't cover.
func (s *Screen) ownFilters(c *kit.Context, pg *state.OpenPage, d *state.PageBlock) {
	if len(d.Block.Filters) == 0 {
		return
	}
	title := d.Block.Title
	if title == "" {
		title = d.View
	}
	kit.FilterBar(c, "Filters of "+title, func() {
		for _, f := range d.Block.Filters {
			v, given := d.Values[f.Param]
			if !given {
				v = f.Value
			}
			if filterControl(c, f, &v).Changed {
				s.st.OpenPages.SetBlockFilter(pg.Ref, d.Place, f.Param, v)
			}
		}
	})
}

// headingBlock is a section title.
func headingBlock(b Block) {
	if h, ok := b.Spec.Spec.(*view.HeadingBlock); ok {
		kit.Heading(b.C, h.Heading)
	}
}

// textBlock is Markdown as in the chat: no raw HTML, and links open only
// through SafeLink, jenab:// links in the app.
func textBlock(b Block) {
	t, ok := b.Spec.Spec.(*view.TextBlock)
	if !ok {
		return
	}
	s := b.Screen
	key := blockKey{b.Page.Ref, b.Page.ID, b.Place}
	md := s.md[key]
	if md == nil {
		md = &kit.Markdown{Own: s.own, CodeLink: state.CodeLink}
		s.md[key] = md
	}
	md.ViewAs(b.C, b.Place, state.MarkLinks(t.Text))
}

// cardBlock is a titled frame around rows of blocks, on a grid of its
// own.
func cardBlock(b Block) {
	title := ""
	if cb, ok := b.Spec.Spec.(*view.CardBlock); ok {
		title = cb.Card
	}
	kit.TitledCard(b.C, title, "", func() {
		b.Screen.rows(b.C, b.Page, b.Spec.Rows, b.Place+".")
	})
}

// filterBlock is a page filter shown here instead of in the header.
func filterBlock(b Block) {
	fb, ok := b.Spec.Spec.(*view.FilterBlock)
	if !ok || b.Page.Page == nil {
		return
	}
	for _, f := range b.Page.Page.Filters {
		if f.Param == fb.Filter {
			kit.FilterBar(b.C, "Filter "+cmpOr(f.Label, f.Param), func() {
				b.Screen.pageFilter(b.C, b.Page, f)
			})
			return
		}
	}
	// Validation refuses it (view.Check); a page read some other way says
	// so in its place rather than leave a gap.
	kit.Alert(b.C, kit.Amber, "Filter "+fb.Filter, NoFilter)
}

// NoFilter is what a filter block shows when the page has no filter of its
// param.
const NoFilter = "This filter isn't defined on the page."

// buttonBlock is a page's button: in its tone, or outlined without one.
// It runs a page action, which asks first with confirm.
func buttonBlock(b Block) {
	bb, ok := b.Spec.Spec.(*view.ButtonBlock)
	if !ok {
		return
	}
	var btn kit.Element
	if bb.Tone != "" {
		btn = kit.ToneButton(b.C, bb.Button, kit.Tone(bb.Tone))
	} else {
		btn = kit.Button(b.C, bb.Button, kit.Outline)
	}
	btn.AlignSelf(kit.Start)
	if btn.Clicked() {
		b.Screen.st.OpenPages.Action(b.Page.Ref, view.Action{Label: bb.Button, RunPipeline: bb.RunPipeline,
			OpenPage: bb.OpenPage, OpenForm: bb.OpenForm, Confirm: bb.Confirm})
	}
}

// imageBlock is a picture from the project's bucket, read through the
// bucket service as the file view reads one, and drawn by the kit (MyGo
// has no <img>). A key that is no picture, or is gone, says so.
func imageBlock(b Block) {
	ib, ok := b.Spec.Spec.(*view.ImageBlock)
	if !ok {
		return
	}
	c, st := b.C, b.Screen.st
	p := b.Page.Ref.Project
	label := cmpOr(ib.Alt, state.NameOf(ib.Image))
	v := st.Files.View(p, ib.Image, st.Shell.Rev[p])
	o := v.Object
	switch {
	case v.NotFound:
		kit.Alert(c, kit.Amber, "Can't show "+label, ib.Image+" no longer exists. It was deleted or moved.")
	case v.Err != "":
		kit.Alert(c, kit.Amber, "Can't show "+label, v.Err)
	case o == nil || (!v.Loaded && v.ReadErr == ""):
		kit.Spinner(c, "Loading "+label).AlignSelf(kit.Center)
	case state.KindOf(o.MIME) != state.KindImage:
		kit.Alert(c, kit.Amber, "Can't show "+label, ib.Image+" is not a picture.")
	case v.ReadErr != "":
		kit.Alert(c, kit.Amber, "Can't show "+label, v.ReadErr)
	case v.Data == nil && o.Size > state.ImageLimit:
		// Files.View reads no picture over the limit.
		kit.Alert(c, kit.Amber, "Can't show "+label, TooLarge)
	default:
		if _, ok := kit.Picture(c, o.SHA256, v.Data, label, PictureHeight); !ok {
			kit.Alert(c, kit.Amber, "Can't show "+label, "The picture can't be read.")
		}
	}
}

// TooLarge is what an image block shows for a picture over
// state.ImageLimit, which isn't read.
const TooLarge = "This picture is too large to show here."

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
