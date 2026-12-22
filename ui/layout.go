package ui

import (
	"errors"
	"fmt"

	"github.com/charmbracelet/x/ansi"
)

// ErrRegionContainsInput is returned when hiding a region would also hide the
// input widget.
var ErrRegionContainsInput = errors.New("region contains input and cannot be hidden")

// Layout limits keep malformed or generated configuration from creating
// unbounded trees or arithmetic inputs.
const (
	MaxLayoutCells = 1 << 14
	MaxLayoutDepth = 64
	MaxLayoutNodes = 4096
)

// Node type names in the canonical layout tree. Pane and bar leaves reference
// resources by name.
const (
	LayoutTypeRow       = "row"
	LayoutTypeColumn    = "column"
	LayoutTypeInput     = "input"
	LayoutTypeSeparator = "separator"
	LayoutTypePane      = "pane"
	LayoutTypeBar       = "bar"

	// OutputPaneName is the pre-created system pane that receives the MUD
	// output, local echo, and prompts.
	OutputPaneName = "output"
)

// PaneBorder is the closed set of pane border modes. The zero value has
// PaneBorderFull semantics, matching an omitted border field.
type PaneBorder string

const (
	PaneBorderFull       PaneBorder = "full"
	PaneBorderHorizontal PaneBorder = "horizontal"
	PaneBorderNone       PaneBorder = "none"
)

// PaneAlign is the closed set of vertical alignments for sparse pane content
// (when wrapped rows are fewer than the pane height). The zero value selects
// the pane's default: bottom for the reserved output pane and top for every
// other pane.
type PaneAlign string

const (
	PaneAlignTop    PaneAlign = "top"
	PaneAlignBottom PaneAlign = "bottom"
)

// InputBorder is the closed set of input border modes in normal command-line
// mode. The zero value has InputBorderHorizontal semantics, matching an
// omitted border field. Expanded input modes (draft editor, search, picker)
// always restore horizontal borders while active.
type InputBorder string

const (
	InputBorderHorizontal InputBorder = "horizontal"
	InputBorderTop        InputBorder = "top"
	InputBorderBottom     InputBorder = "bottom"
	InputBorderNone       InputBorder = "none"
)

// LayoutSizeKind identifies how a node is sized along its parent's axis.
type LayoutSizeKind uint8

const (
	// LayoutSizeDefault marks an omitted declaration size. Normalization chooses
	// the axis-aware default; the allocator treats it as Fraction(1).
	LayoutSizeDefault LayoutSizeKind = iota
	LayoutSizeCells
	LayoutSizeFraction
	LayoutSizePercent
	LayoutSizeAuto
)

// LayoutSize is one main-axis sizing rule. Value is cells, fraction weight,
// or an integer percentage according to Kind; it is zero for Default and Auto.
type LayoutSize struct {
	Kind  LayoutSizeKind
	Value int
}

// Cells returns a fixed-cell sizing rule.
func Cells(cells int) LayoutSize { return LayoutSize{Kind: LayoutSizeCells, Value: cells} }

// Fraction returns a weighted share of the space left by non-fractional tracks.
func Fraction(weight int) LayoutSize {
	return LayoutSize{Kind: LayoutSizeFraction, Value: weight}
}

// Percent returns an integer percentage of the parent's extent after gaps.
func Percent(percent int) LayoutSize {
	return LayoutSize{Kind: LayoutSizePercent, Value: percent}
}

// AutoSize returns a rule that uses the widget's measured preferred size.
func AutoSize() LayoutSize { return LayoutSize{Kind: LayoutSizeAuto} }

// ScrollTail sizes the live rows inside a scrolled pane. A zero value
// disables splitting. Size is in rows or a percentage of content height.
// Zero bounds mean one live row minimum and no explicit maximum.
type ScrollTail struct {
	Size    LayoutSize
	MinSize int
	MaxSize int
}

// LayoutTree is the representation shared across the layout pipeline. Raw Lua
// table shape is normalized before construction.
type LayoutTree struct {
	Root LayoutNode
}

// LayoutNode is either a row/column container or a leaf. Pane and bar leaves
// use Name to select a resource. ID identifies a hideable structural region
// and is valid only on non-root containers. Size, MinSize, and MaxSize apply
// along the parent's axis. The root has no parent and cannot carry those
// constraints or visibility state. Gap and Dividers are container-only: Gap
// reserves cells between active children, and Dividers draws a rule between
// them when their borders do not already provide one. Hidden is the
// local hidden state: valid on identified regions and pane
// placements (name is the runtime handle for the latter). Title, Border,
// Align and ScrollTail are pane-only; InputBorder is input-only; SeparatorChar is
// separator-only. A non-nil empty Title deliberately suppresses title text,
// while nil requests the pane resource's generated title.
type LayoutNode struct {
	Type          string
	Name          string
	ID            string
	Children      []LayoutNode
	Size          LayoutSize
	MinSize       *int
	MaxSize       *int
	Gap           int
	Dividers      bool
	Hidden        bool
	Title         *string
	Border        PaneBorder
	Align         PaneAlign
	ScrollTail    ScrollTail
	InputBorder   InputBorder
	SeparatorChar string
}

// IsContainer reports whether n divides its rectangle among children.
func (n LayoutNode) IsContainer() bool {
	return n.Type == LayoutTypeRow || n.Type == LayoutTypeColumn
}

// DefaultLayoutTree is the recovery layout, usable before Lua core is loaded.
// Core scripts install the normal arrangement, including the status bar.
func DefaultLayoutTree() LayoutTree {
	return LayoutTree{Root: LayoutNode{
		Type: LayoutTypeColumn,
		Children: []LayoutNode{
			{Type: LayoutTypePane, Name: OutputPaneName, Border: PaneBorderNone, Size: Fraction(1)},
			{Type: LayoutTypeInput, Size: AutoSize()},
		},
	}}
}

// NormalizeLayoutTree validates and copies a declaration in one pass,
// resolving omitted sizes along each parent's axis. Lua and Go callers use
// the same defaults. Application-level requirements, such as the mandatory
// input widget, belong to the loader.
func NormalizeLayoutTree(tree LayoutTree) (LayoutTree, error) {
	state := layoutValidation{
		ids:       make(map[string]string),
		resources: make(map[layoutResourceKey]string),
	}
	root, err := state.node(tree.Root, "root", 0, true, "")
	if err != nil {
		return LayoutTree{}, err
	}
	return LayoutTree{Root: root}, nil
}

// RegionHidden reports the local hidden state of a structural region.
func (t LayoutTree) RegionHidden(id string) (hidden, found bool) {
	if id == "" {
		return false, false
	}
	return t.hidden(regionMatch(id))
}

// WithRegionVisibility returns a tree with one region’s hidden state updated.
// Hiding a region that holds the input widget at any depth fails with
// ErrRegionContainsInput without copying or mutating the tree.
func (t LayoutTree) WithRegionVisibility(id string, visible bool) (updated LayoutTree, found, changed bool, err error) {
	if id == "" {
		return t, false, false, nil
	}
	return t.withVisibility(regionMatch(id), visible)
}

// PaneHidden reports the local hidden state of a named pane.
func (t LayoutTree) PaneHidden(name string) (hidden, found bool) {
	if name == "" {
		return false, false
	}
	return t.hidden(paneMatch(name))
}

// WithPaneVisibility returns a tree with the named pane's hidden state
// updated.
func (t LayoutTree) WithPaneVisibility(name string, visible bool) (updated LayoutTree, found, changed bool) {
	if name == "" {
		return t, false, false
	}
	updated, found, changed, _ = t.withVisibility(paneMatch(name), visible)
	return updated, found, changed
}

type layoutValidation struct {
	ids       map[string]string
	resources map[layoutResourceKey]string
	nodes     int
	inputs    int // input leaves seen so far, for the hidden-region check
}

type layoutResourceKey struct {
	typeName string
	name     string
}

func (v *layoutValidation) node(node LayoutNode, path string, depth int, root bool, parentType string) (LayoutNode, error) {
	v.nodes++
	if v.nodes > MaxLayoutNodes {
		return LayoutNode{}, fmt.Errorf("%s: layout exceeds the limit of %d nodes", path, MaxLayoutNodes)
	}
	if depth > MaxLayoutDepth {
		return LayoutNode{}, fmt.Errorf("%s: layout exceeds the maximum depth of %d", path, MaxLayoutDepth)
	}
	if node.Type == "" {
		return LayoutNode{}, fmt.Errorf("%s: type must be a non-empty string", path)
	}
	switch node.Type {
	case LayoutTypePane, LayoutTypeBar:
		if node.Name == "" {
			return LayoutNode{}, fmt.Errorf("%s: %s requires a non-empty name", path, node.Type)
		}
		key := layoutResourceKey{typeName: node.Type, name: node.Name}
		if previous, exists := v.resources[key]; exists {
			return LayoutNode{}, fmt.Errorf("%s: duplicate %s name %q (already used at %s)", path, node.Type, node.Name, previous)
		}
		v.resources[key] = path
	case LayoutTypeRow, LayoutTypeColumn, LayoutTypeInput, LayoutTypeSeparator:
		if node.Name != "" {
			return LayoutNode{}, fmt.Errorf("%s: name is only valid on pane and bar leaves", path)
		}
	default:
		return LayoutNode{}, fmt.Errorf("%s: unknown type %q", path, node.Type)
	}
	if node.ID != "" {
		if root {
			return LayoutNode{}, fmt.Errorf("%s: the root cannot have an id", path)
		}
		if !node.IsContainer() {
			return LayoutNode{}, fmt.Errorf("%s: id is only valid on row and column regions", path)
		}
		if previous, exists := v.ids[node.ID]; exists {
			return LayoutNode{}, fmt.Errorf("%s: duplicate id %q (already used at %s)", path, node.ID, previous)
		}
		v.ids[node.ID] = path
	}

	if root {
		if node.Size != (LayoutSize{}) || node.MinSize != nil || node.MaxSize != nil {
			return LayoutNode{}, fmt.Errorf("%s: the root cannot have size, min_size, or max_size", path)
		}
		if node.Hidden {
			return LayoutNode{}, fmt.Errorf("%s: the root cannot be hidden", path)
		}
	} else if err := validateNodeSize(node, path); err != nil {
		return LayoutNode{}, err
	}
	if node.Hidden && !nodeHideable(node) {
		return LayoutNode{}, fmt.Errorf("%s: hidden is only valid on a pane or an identified row or column region", path)
	}
	if !root && node.Size.Kind == LayoutSizeAuto && parentType == LayoutTypeRow {
		return LayoutNode{}, fmt.Errorf("%s.size: intrinsic width is not supported; use cells, %%, or fr", path)
	}

	if !root && node.Size.Kind == LayoutSizeDefault {
		node.Size = Fraction(1)
		if parentType == LayoutTypeColumn {
			switch node.Type {
			case LayoutTypeInput, LayoutTypeBar, LayoutTypeSeparator:
				node.Size = AutoSize()
			}
		}
	}
	if node.MinSize != nil {
		value := *node.MinSize
		node.MinSize = &value
	}
	if node.MaxSize != nil {
		value := *node.MaxSize
		node.MaxSize = &value
	}
	if node.Title != nil {
		value := *node.Title
		node.Title = &value
	}

	if tail := node.ScrollTail; tail != (ScrollTail{}) {
		if node.Type != LayoutTypePane {
			return LayoutNode{}, fmt.Errorf("%s: scroll_tail is only valid on panes", path)
		}
		if tail.Size.Kind != LayoutSizeCells && tail.Size.Kind != LayoutSizePercent {
			return LayoutNode{}, fmt.Errorf("%s.scroll_tail: size must be a row count or percentage", path)
		}
		maximum := tail.MaxSize
		if maximum == 0 {
			maximum = MaxLayoutCells
		}
		if err := validateSizing(tail.Size, tail.MinSize, maximum, path+".scroll_tail"); err != nil {
			return LayoutNode{}, err
		}
	}

	if node.IsContainer() {
		if node.Gap < 0 || node.Gap > MaxLayoutCells {
			return LayoutNode{}, fmt.Errorf("%s: gap must be between 0 and %d cells", path, MaxLayoutCells)
		}
		if node.Title != nil || node.Border != "" || node.Align != "" || node.InputBorder != "" || node.SeparatorChar != "" {
			return LayoutNode{}, fmt.Errorf("%s: title, border, align, and separator char are only valid on leaves", path)
		}
		inputsBefore := v.inputs
		if node.Children != nil {
			children := make([]LayoutNode, len(node.Children))
			for i, child := range node.Children {
				childPath := fmt.Sprintf("%s.children[%d]", path, i+1)
				normalized, err := v.node(child, childPath, depth+1, false, node.Type)
				if err != nil {
					return LayoutNode{}, err
				}
				children[i] = normalized
			}
			node.Children = children
		}
		// The region API refuses to hide a region holding the input at
		// runtime; a layout cannot declare one hidden either.
		if node.Hidden && v.inputs > inputsBefore {
			return LayoutNode{}, fmt.Errorf("%s: region %q contains input and cannot be hidden", path, node.ID)
		}
		return node, nil
	}
	if node.Type == LayoutTypeInput {
		v.inputs++
	}

	if len(node.Children) != 0 {
		return LayoutNode{}, fmt.Errorf("%s: leaf %q cannot have children", path, node.Type)
	}
	if node.Children != nil {
		node.Children = []LayoutNode{}
	}
	if node.Gap != 0 {
		return LayoutNode{}, fmt.Errorf("%s: gap is only valid on row and column containers", path)
	}
	if node.Dividers {
		return LayoutNode{}, fmt.Errorf("%s: dividers are only valid on row and column containers", path)
	}
	if err := validateLeafFields(node, path); err != nil {
		return LayoutNode{}, err
	}
	return node, nil
}

func validateNodeSize(node LayoutNode, path string) error {
	minimum, maximum := 0, MaxLayoutCells
	if node.MinSize != nil {
		minimum = *node.MinSize
	}
	if node.MaxSize != nil {
		maximum = *node.MaxSize
	}
	return validateSizing(node.Size, minimum, maximum, path)
}

// validateSizing checks a preferred size and its bounds.
func validateSizing(size LayoutSize, minimum, maximum int, path string) error {
	if err := validateLayoutSize(size); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if minimum < 0 || minimum > MaxLayoutCells {
		return fmt.Errorf("%s: min_size must be between 0 and %d cells", path, MaxLayoutCells)
	}
	if maximum < 1 || maximum > MaxLayoutCells {
		return fmt.Errorf("%s: max_size must be between 1 and %d cells", path, MaxLayoutCells)
	}
	if minimum > maximum {
		return fmt.Errorf("%s: min_size must not exceed max_size", path)
	}
	if size.Kind == LayoutSizeCells {
		if size.Value < minimum {
			return fmt.Errorf("%s: fixed size %d is below min_size %d", path, size.Value, minimum)
		}
		if size.Value > maximum {
			return fmt.Errorf("%s: fixed size %d exceeds max_size %d", path, size.Value, maximum)
		}
	}
	return nil
}

// validateLayoutSize validates a single layout sizing rule.
func validateLayoutSize(size LayoutSize) error {
	switch size.Kind {
	case LayoutSizeDefault, LayoutSizeAuto:
		if size.Value != 0 {
			return fmt.Errorf("layout size kind %d does not accept a value", size.Kind)
		}
	case LayoutSizeCells, LayoutSizeFraction:
		if size.Value < 1 || size.Value > MaxLayoutCells {
			return fmt.Errorf("layout size must be between 1 and %d", MaxLayoutCells)
		}
	case LayoutSizePercent:
		if size.Value < 1 || size.Value > 100 {
			return fmt.Errorf("layout percentage must be between 1 and 100")
		}
	default:
		return fmt.Errorf("unknown layout size kind %d", size.Kind)
	}
	return nil
}

func nodeHideable(node LayoutNode) bool {
	return (node.IsContainer() && node.ID != "") || node.Type == LayoutTypePane
}

func validateLeafFields(node LayoutNode, path string) error {
	switch node.Type {
	case LayoutTypePane:
		switch node.Border {
		case "", PaneBorderFull, PaneBorderHorizontal, PaneBorderNone:
		default:
			return fmt.Errorf("%s.border must be %q, %q, or %q", path, PaneBorderFull, PaneBorderHorizontal, PaneBorderNone)
		}
		switch node.Align {
		case "", PaneAlignTop, PaneAlignBottom:
		default:
			return fmt.Errorf("%s.align must be %q or %q", path, PaneAlignTop, PaneAlignBottom)
		}
		if node.InputBorder != "" {
			return fmt.Errorf("%s: input border is only valid on input leaves", path)
		}
		if node.SeparatorChar != "" {
			return fmt.Errorf("%s: char is only valid on separator leaves", path)
		}
	case LayoutTypeInput:
		switch node.InputBorder {
		case "", InputBorderHorizontal, InputBorderTop, InputBorderBottom, InputBorderNone:
		default:
			return fmt.Errorf("%s.border must be %q, %q, %q, or %q", path, InputBorderHorizontal, InputBorderTop, InputBorderBottom, InputBorderNone)
		}
		if node.Title != nil || node.Border != "" || node.Align != "" || node.SeparatorChar != "" {
			return fmt.Errorf("%s: input only accepts border presentation fields", path)
		}
	case LayoutTypeSeparator:
		if node.Title != nil || node.Border != "" || node.InputBorder != "" || node.Align != "" {
			return fmt.Errorf("%s: title, border, and align are only valid on pane or input leaves", path)
		}
		if node.SeparatorChar != "" && ansi.StringWidth(node.SeparatorChar) != 1 {
			return fmt.Errorf("%s.char must occupy exactly one terminal cell", path)
		}
	case LayoutTypeBar:
		if node.Title != nil || node.Border != "" || node.InputBorder != "" || node.Align != "" || node.SeparatorChar != "" {
			return fmt.Errorf("%s: %s does not accept presentation fields", path, node.Type)
		}
	}
	return nil
}

func regionMatch(id string) func(LayoutNode) bool {
	return func(node LayoutNode) bool { return node.ID == id }
}

func paneMatch(name string) func(LayoutNode) bool {
	return func(node LayoutNode) bool { return node.Type == LayoutTypePane && node.Name == name }
}

func (t LayoutTree) hidden(match func(LayoutNode) bool) (hidden, found bool) {
	node, found := t.find(match)
	return node.Hidden, found
}

// withVisibility copies only the path to the matched placement. Published
// trees remain immutable; unchanged, unknown, or rejected placements need no
// new snapshot.
func (t LayoutTree) withVisibility(match func(LayoutNode) bool, visible bool) (updated LayoutTree, found, changed bool, err error) {
	var update func(LayoutNode) (LayoutNode, bool, bool, error)
	update = func(node LayoutNode) (LayoutNode, bool, bool, error) {
		if match(node) {
			hidden := !visible
			if hidden && node.IsContainer() {
				if _, hasInput := (LayoutTree{Root: node}).find(isInput); hasInput {
					return node, true, false, ErrRegionContainsInput
				}
			}
			if node.Hidden == hidden {
				return node, true, false, nil
			}
			node.Hidden = hidden
			return node, true, true, nil
		}
		for i, child := range node.Children {
			updated, found, changed, err := update(child)
			if !found {
				continue
			}
			if err != nil {
				return node, true, false, err
			}
			if changed {
				node.Children = append([]LayoutNode(nil), node.Children...)
				node.Children[i] = updated
			}
			return node, true, changed, nil
		}
		return node, false, false, nil
	}

	root, found, changed, err := update(t.Root)
	if err != nil {
		return t, found, false, err
	}
	if changed {
		t.Root = root
	}
	return t, found, changed, nil
}

// find returns the uniquely identified placement without folding ancestor state.
func (t LayoutTree) find(match func(LayoutNode) bool) (LayoutNode, bool) {
	var walk func(LayoutNode) (LayoutNode, bool)
	walk = func(node LayoutNode) (LayoutNode, bool) {
		if match(node) {
			return node, true
		}
		for _, child := range node.Children {
			if found, ok := walk(child); ok {
				return found, true
			}
		}
		return LayoutNode{}, false
	}
	return walk(t.Root)
}

func isInput(node LayoutNode) bool {
	return node.Type == LayoutTypeInput
}
