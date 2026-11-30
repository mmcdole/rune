package lua

import (
	"fmt"
	"math"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

// nonEmptyStringArg reads argument 1 as a non-empty string or returns a
// caller-attributed error naming api and argName.
func nonEmptyStringArg(c *script.Call, api, argName string) (string, error) {
	if v := c.Arg(1); v.Kind() == script.KindString && v.Str() != "" {
		return v.Str(), nil
	}
	return "", c.Errorf("%s: %s must be a non-empty string", api, argName)
}

// finiteInt returns v's integer value when v is a finite whole number in [min, max].
func finiteInt(v script.Value, min, max int) (int, bool) {
	if v.Kind() != script.KindNumber {
		return 0, false
	}
	n := v.Num()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n ||
		n < float64(min) || n > float64(max) {
		return 0, false
	}
	return int(n), true
}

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
	return nonEmptyStringArg(c, t.api+operation, t.argName)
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

	var hasHidden bool
	var childrenVal script.Value
	var fieldErr error
	tbl.Each(func(k, v script.Value) bool {
		if k.Kind() != script.KindString {
			fieldErr = fmt.Errorf("%s field names must be strings, got %s", path, k.Kind())
			return false
		}
		field := k.Str()
		if !allowed[field] {
			fieldErr = fmt.Errorf("%s has unknown field %q", path, field)
			return false
		}
		if root && (field == "id" || field == "size" || field == "min_size" || field == "max_size" || field == "hidden") {
			fieldErr = fmt.Errorf("%s.%s is not allowed on the root node", path, field)
			return false
		}
		switch field {
		case "type":
			// already read above
		case "name":
			if v.Kind() != script.KindString || v.Str() == "" {
				fieldErr = fmt.Errorf("%s.name must be a non-empty string, got %s", path, v.Kind())
				return false
			}
			node.Name = v.Str()
		case "id":
			if v.Kind() != script.KindString || v.Str() == "" {
				fieldErr = fmt.Errorf("%s.id must be a non-empty string, got %s", path, v.Kind())
				return false
			}
			node.ID = v.Str()
		case "size":
			node.Size, fieldErr = parseNodeSize(v, path+".size")
		case "min_size":
			var cells int
			cells, fieldErr = parseIntegerValue(v, path+".min_size", 0, ui.MaxLayoutCells)
			if fieldErr == nil {
				node.MinSize = &cells
			}
		case "max_size":
			var cells int
			cells, fieldErr = parseIntegerValue(v, path+".max_size", 1, ui.MaxLayoutCells)
			if fieldErr == nil {
				node.MaxSize = &cells
			}
		case "hidden":
			hasHidden = true
			if v.Kind() != script.KindBool {
				fieldErr = fmt.Errorf("%s.hidden must be a boolean, got %s", path, v.Kind())
				return false
			}
			node.Hidden = v.Bool()
		case "gap":
			node.Gap, fieldErr = parseIntegerValue(v, path+".gap", 0, ui.MaxLayoutCells)
		case "dividers":
			if v.Kind() != script.KindBool {
				fieldErr = fmt.Errorf("%s.dividers must be a boolean, got %s", path, v.Kind())
				return false
			}
			node.Dividers = v.Bool()
		case "children":
			childrenVal = v
		case "title":
			if v.Kind() != script.KindString {
				fieldErr = fmt.Errorf("%s.title must be a string, got %s", path, v.Kind())
				return false
			}
			title := v.Str()
			node.Title = &title
		case "border":
			if v.Kind() != script.KindString {
				fieldErr = fmt.Errorf("%s.border must be a string, got %s", path, v.Kind())
				return false
			}
			node.Border = ui.PaneBorder(v.Str())
		case "char":
			if v.Kind() != script.KindString {
				fieldErr = fmt.Errorf("%s.char must be a string, got %s", path, v.Kind())
				return false
			}
			node.SeparatorChar = v.Str()
		}
		return fieldErr == nil
	})
	if fieldErr != nil {
		return ui.LayoutNode{}, fieldErr
	}

	// A pane placement is addressed by name; a region needs an id so it
	// can be shown again.
	if hasHidden && node.Type != ui.LayoutTypePane && node.ID == "" {
		return ui.LayoutNode{}, fmt.Errorf("%s.hidden requires an id so the region can be shown again", path)
	}

	if node.IsContainer() {
		if childrenVal.Kind() != script.KindTable {
			return ui.LayoutNode{}, fmt.Errorf("%s.children must be an array, got %s", path, childrenVal.Kind())
		}
		items := childrenVal.Table()
		if err := validateLayoutArray(items, path+".children"); err != nil {
			return ui.LayoutNode{}, err
		}
		count := items.Len()
		node.Children = make([]ui.LayoutNode, 0, count)
		for i := 1; i <= count; i++ {
			item := items.Index(i)
			childPath := fmt.Sprintf("%s.children[%d]", path, i)
			if item.Kind() != script.KindTable {
				return ui.LayoutNode{}, fmt.Errorf("%s must be a table, got %s", childPath, item.Kind())
			}
			child, err := p.parseTable(item.Table(), childPath, depth+1, false)
			if err != nil {
				return ui.LayoutNode{}, err
			}
			node.Children = append(node.Children, child)
		}
	}

	return node, nil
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

func parseIntegerValue(value script.Value, path string, min, max int) (int, error) {
	if n, ok := finiteInt(value, min, max); ok {
		return n, nil
	}
	if value.Kind() != script.KindNumber {
		return 0, fmt.Errorf("%s must be an integer, got %s", path, value.Kind())
	}
	n := value.Num()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
		return 0, fmt.Errorf("%s must be a finite integer", path)
	}
	return 0, fmt.Errorf("%s must be between %d and %d", path, min, max)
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
