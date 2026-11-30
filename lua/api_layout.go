package lua

import (
	"fmt"
	"math"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

// visibilityTarget parameterizes layout visibility primitives across panes
// (addressed by name) and structural regions (addressed by id).
type visibilityTarget struct {
	api         string
	argName     string
	hidden      func(ui.LayoutTree, string) (bool, bool)
	withVisible func(ui.LayoutTree, string, bool) (ui.LayoutTree, bool, bool)
	checkHide   bool // refuse hiding a region that contains the input widget
}

var (
	paneVisibility = visibilityTarget{
		api:         "rune.pane.",
		argName:     "name",
		hidden:      ui.LayoutTree.PaneHidden,
		withVisible: ui.LayoutTree.WithPaneVisibility,
	}
	regionVisibility = visibilityTarget{
		api:         "rune.ui.regions.",
		argName:     "id",
		hidden:      ui.LayoutTree.RegionHidden,
		withVisible: ui.LayoutTree.WithRegionVisibility,
		checkHide:   true,
	}
)

func (t visibilityTarget) key(c *script.Call, operation string) (string, error) {
	if v := c.Arg(1); v.Kind() == script.KindString && v.Str() != "" {
		return v.Str(), nil
	}
	return "", c.Errorf("%s%s: %s must be a non-empty string", t.api, operation, t.argName)
}

// setLayout parses, validates, and commits a root-node layout tree. Any
// failure leaves both the active tree and the UI alone.
func (e *Engine) setLayout(c *script.Call) error {
	candidate, err := parseLayout(c.Table(1))
	if err != nil {
		return c.Errorf("rune.ui.layout: %v", err)
	}

	e.layout = candidate
	e.host.OnLayoutChange()
	return nil
}

func (e *Engine) setVisibility(target visibilityTarget, operation string, visible bool) script.GoFunc {
	return func(c *script.Call) error {
		key, err := target.key(c, operation)
		if err != nil {
			return err
		}
		if !visible && target.checkHide && e.refuseHidingInput(c, operation, key) {
			return nil
		}
		updated, found, changed := target.withVisible(e.layout, key, visible)
		c.Return(found)
		if !changed {
			return nil
		}
		e.layout = updated
		e.host.OnLayoutChange()
		return nil
	}
}

func (e *Engine) toggleVisibility(target visibilityTarget) script.GoFunc {
	return func(c *script.Call) error {
		key, err := target.key(c, "toggle")
		if err != nil {
			return err
		}
		hidden, found := target.hidden(e.layout, key)
		if !found {
			c.Return(false)
			return nil
		}
		if !hidden && target.checkHide && e.refuseHidingInput(c, "toggle", key) {
			return nil
		}
		updated, _, changed := target.withVisible(e.layout, key, hidden)
		e.layout = updated
		c.Return(true)
		if changed {
			e.host.OnLayoutChange()
		}
		return nil
	}
}

func (e *Engine) isHidden(target visibilityTarget) script.GoFunc {
	return func(c *script.Call) error {
		key, err := target.key(c, "is_hidden")
		if err != nil {
			return err
		}
		hidden, found := target.hidden(e.layout, key)
		if !found {
			c.Return(nil)
			return nil
		}
		c.Return(hidden)
		return nil
	}
}

// GetLayout returns the current canonical layout tree.
func (e *Engine) GetLayout() ui.LayoutTree {
	return e.layout
}

// parseLayout reads a root-node table and validates the complete tree. Any
// failure leaves the caller's active layout untouched.
func parseLayout(tbl script.TableView) (ui.LayoutTree, error) {
	state := layoutNodeParser{active: make(map[uintptr]bool)}
	root, err := state.parseTable(tbl, "root", 0, true)
	if err != nil {
		return ui.LayoutTree{}, err
	}
	tree, err := ui.NormalizeLayoutTree(ui.LayoutTree{Root: root})
	if err != nil {
		return ui.LayoutTree{}, err
	}
	if state.inputs != 1 {
		return ui.LayoutTree{}, fmt.Errorf("layout must contain exactly one input node; got %d", state.inputs)
	}
	return tree, nil
}

type layoutNodeParser struct {
	active map[uintptr]bool
	nodes  int
	inputs int
}

func (p *layoutNodeParser) parse(
	value script.Value,
	path string,
	depth int,
	root bool,
) (ui.LayoutNode, error) {
	if value.Kind() != script.KindTable {
		return ui.LayoutNode{}, fmt.Errorf("%s must be a table, got %s", path, value.Kind())
	}
	return p.parseTable(value.Table(), path, depth, root)
}

func (p *layoutNodeParser) parseTable(
	tbl script.TableView,
	path string,
	depth int,
	root bool,
) (ui.LayoutNode, error) {
	if depth > ui.MaxLayoutDepth {
		return ui.LayoutNode{}, fmt.Errorf("%s exceeds the maximum layout depth of %d", path, ui.MaxLayoutDepth)
	}
	p.nodes++
	if p.nodes > ui.MaxLayoutNodes {
		return ui.LayoutNode{}, fmt.Errorf("layout exceeds the maximum of %d nodes", ui.MaxLayoutNodes)
	}

	if p.active[tbl.Id()] {
		return ui.LayoutNode{}, fmt.Errorf("%s contains a cycle", path)
	}
	p.active[tbl.Id()] = true
	defer delete(p.active, tbl.Id())

	typeValue := tbl.Field("type")
	if typeValue.Kind() != script.KindString || typeValue.Str() == "" {
		return ui.LayoutNode{}, fmt.Errorf("%s.type must be a non-empty string, got %s", path, typeValue.Kind())
	}
	node := ui.LayoutNode{Type: typeValue.Str()}
	if node.Type == ui.LayoutTypeInput {
		p.inputs++
	}
	allowed, ok := layoutAllowedFields[node.Type]
	if !ok {
		return ui.LayoutNode{}, fmt.Errorf("%s: unknown type %q", path, node.Type)
	}
	if err := validateLayoutFields(tbl, path, allowed); err != nil {
		return ui.LayoutNode{}, err
	}
	var err error
	if node.Name, err = optNonEmptyString(tbl, path, "name"); err != nil {
		return ui.LayoutNode{}, err
	}
	if node.ID, err = optNonEmptyString(tbl, path, "id"); err != nil {
		return ui.LayoutNode{}, err
	}

	if root {
		for _, field := range []string{"id", "size", "min_size", "max_size", "hidden"} {
			if tbl.Field(field).Kind() != script.KindNil {
				return ui.LayoutNode{}, fmt.Errorf("%s.%s is not allowed on the root node", path, field)
			}
		}
	} else {
		if node.Size, err = parseNodeSize(tbl.Field("size"), path+".size"); err != nil {
			return ui.LayoutNode{}, err
		}
		if node.MinSize, err = parseOptionalCells(tbl.Field("min_size"), path+".min_size", 0); err != nil {
			return ui.LayoutNode{}, err
		}
		if node.MaxSize, err = parseOptionalCells(tbl.Field("max_size"), path+".max_size", 1); err != nil {
			return ui.LayoutNode{}, err
		}
		// A pane placement is addressed by name; a region needs an id so it
		// can be shown again.
		if tbl.Field("hidden").Kind() != script.KindNil && node.Type != ui.LayoutTypePane && node.ID == "" {
			return ui.LayoutNode{}, fmt.Errorf("%s.hidden requires an id so the region can be shown again", path)
		}
		if node.Hidden, err = optBool(tbl, path, "hidden"); err != nil {
			return ui.LayoutNode{}, err
		}
	}

	if node.IsContainer() {
		gap, err := parseOptionalInteger(tbl.Field("gap"), path+".gap", 0, ui.MaxLayoutCells)
		if err != nil {
			return ui.LayoutNode{}, err
		}
		node.Gap = gap
		if node.Dividers, err = optBool(tbl, path, "dividers"); err != nil {
			return ui.LayoutNode{}, err
		}

		children := tbl.Field("children")
		if children.Kind() != script.KindTable {
			return ui.LayoutNode{}, fmt.Errorf("%s.children must be an array, got %s", path, children.Kind())
		}
		items := children.Table()
		if err := validateLayoutArray(items, path+".children"); err != nil {
			return ui.LayoutNode{}, err
		}
		count := items.Len()
		node.Children = make([]ui.LayoutNode, 0, count)
		for i := 1; i <= count; i++ {
			child, err := p.parse(
				items.Index(i),
				fmt.Sprintf("%s.children[%d]", path, i),
				depth+1,
				false,
			)
			if err != nil {
				return ui.LayoutNode{}, err
			}
			node.Children = append(node.Children, child)
		}
		return node, nil
	}

	if err := parseLeafFields(tbl, &node, path); err != nil {
		return ui.LayoutNode{}, err
	}
	return node, nil
}

var layoutContainerFields = map[string]bool{
	"type": true, "size": true, "min_size": true, "max_size": true,
	"id": true, "children": true, "gap": true, "dividers": true, "hidden": true,
}

var layoutAllowedFields = map[string]map[string]bool{
	ui.LayoutTypeRow:    layoutContainerFields,
	ui.LayoutTypeColumn: layoutContainerFields,
	ui.LayoutTypePane: {
		"type": true, "size": true, "min_size": true, "max_size": true,
		"name": true, "title": true, "border": true, "hidden": true,
	},
	ui.LayoutTypeBar: {
		"type": true, "size": true, "min_size": true, "max_size": true,
		"name": true,
	},
	ui.LayoutTypeSeparator: {
		"type": true, "size": true, "min_size": true, "max_size": true,
		"char": true,
	},
	ui.LayoutTypeInput: {
		"type": true, "size": true, "min_size": true, "max_size": true,
	},
}

// parseLeafFields reads leaf presentation fields. It checks Lua types
// only; closed-set values and cell widths are validated once by
// ui.NormalizeLayoutTree.
func parseLeafFields(tbl script.TableView, node *ui.LayoutNode, path string) error {
	switch node.Type {
	case ui.LayoutTypePane:
		if tbl.Field("title").Kind() != script.KindNil {
			title, err := optString(tbl, path, "title")
			if err != nil {
				return err
			}
			node.Title = &title
		}
		border, err := optString(tbl, path, "border")
		node.Border = ui.PaneBorder(border)
		return err
	case ui.LayoutTypeSeparator:
		var err error
		node.SeparatorChar, err = optString(tbl, path, "char")
		return err
	}
	return nil
}

// optString reads an optional string field; an absent field is "".
func optString(tbl script.TableView, path, field string) (string, error) {
	switch v := tbl.Field(field); v.Kind() {
	case script.KindNil:
		return "", nil
	case script.KindString:
		return v.Str(), nil
	default:
		return "", fmt.Errorf("%s.%s must be a string, got %s", path, field, v.Kind())
	}
}

// optNonEmptyString reads an optional string field that, when present, must
// not be empty; an absent field is "".
func optNonEmptyString(tbl script.TableView, path, field string) (string, error) {
	v := tbl.Field(field)
	if v.Kind() == script.KindNil {
		return "", nil
	}
	if v.Kind() != script.KindString || v.Str() == "" {
		return "", fmt.Errorf("%s.%s must be a non-empty string, got %s", path, field, v.Kind())
	}
	return v.Str(), nil
}

// optBool reads an optional boolean field; an absent field is false.
func optBool(tbl script.TableView, path, field string) (bool, error) {
	switch v := tbl.Field(field); v.Kind() {
	case script.KindNil:
		return false, nil
	case script.KindBool:
		return v.Bool(), nil
	default:
		return false, fmt.Errorf("%s.%s must be a boolean, got %s", path, field, v.Kind())
	}
}

func parseNodeSize(value script.Value, path string) (ui.LayoutSize, error) {
	switch value.Kind() {
	case script.KindNil:
		return ui.LayoutSize{}, nil
	case script.KindString:
		size, err := ui.ParseLayoutSize(value.Str())
		if err != nil {
			return ui.LayoutSize{}, fmt.Errorf("%s: %w", path, err)
		}
		return size, nil
	case script.KindNumber:
		cells, err := parseIntegerValue(value, path, 1, ui.MaxLayoutCells)
		if err != nil {
			return ui.LayoutSize{}, err
		}
		return ui.Cells(cells), nil
	default:
		return ui.LayoutSize{}, fmt.Errorf("%s must be a cell count or size string, got %s", path, value.Kind())
	}
}

func parseOptionalCells(value script.Value, path string, min int) (*int, error) {
	if value.Kind() == script.KindNil {
		return nil, nil
	}
	cells, err := parseIntegerValue(value, path, min, ui.MaxLayoutCells)
	if err != nil {
		return nil, err
	}
	return &cells, nil
}

func parseOptionalInteger(value script.Value, path string, min, max int) (int, error) {
	if value.Kind() == script.KindNil {
		return 0, nil
	}
	return parseIntegerValue(value, path, min, max)
}

func parseIntegerValue(value script.Value, path string, min, max int) (int, error) {
	if value.Kind() != script.KindNumber {
		return 0, fmt.Errorf("%s must be an integer, got %s", path, value.Kind())
	}
	n := value.Num()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
		return 0, fmt.Errorf("%s must be a finite integer", path)
	}
	if n < float64(min) || n > float64(max) {
		return 0, fmt.Errorf("%s must be between %d and %d", path, min, max)
	}
	return int(n), nil
}

func validateLayoutFields(tbl script.TableView, path string, allowed map[string]bool) error {
	var validationErr error
	tbl.Each(func(key, _ script.Value) bool {
		if key.Kind() != script.KindString {
			validationErr = fmt.Errorf("%s field names must be strings, got %s", path, key.Kind())
			return false
		}
		if !allowed[key.Str()] {
			validationErr = fmt.Errorf("%s has unknown field %q", path, key.Str())
			return false
		}
		return true
	})
	return validationErr
}

func validateLayoutArray(tbl script.TableView, path string) error {
	length := tbl.Len()
	count := 0
	var validationErr error
	tbl.Each(func(key, _ script.Value) bool {
		count++
		if key.Kind() != script.KindNumber || math.Trunc(key.Num()) != key.Num() ||
			key.Num() < 1 || key.Num() > float64(length) {
			validationErr = fmt.Errorf("%s must be a dense array", path)
			return false
		}
		return true
	})
	if validationErr != nil {
		return validationErr
	}
	if count != length {
		return fmt.Errorf("%s must be a dense array", path)
	}
	return nil
}

// refuseHidingInput returns nil, err to the caller when hiding the region
// would remove the input widget from the layout. Unknown regions are left
// to the caller's own not-found handling.
func (e *Engine) refuseHidingInput(c *script.Call, operation, id string) bool {
	containsInput, found := e.layout.RegionContainsInput(id)
	if !found || !containsInput {
		return false
	}
	c.Return(nil, fmt.Sprintf("rune.ui.regions.%s: region %q contains input and cannot be hidden", operation, id))
	return true
}
