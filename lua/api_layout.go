package lua

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/ui"
)

// Layout returns the current canonical layout tree.
func (e *Engine) Layout() ui.LayoutTree {
	return e.layout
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

// visibilityTarget parameterizes layout visibility primitives across panes
// (addressed by name) and structural regions (addressed by id).
type visibilityTarget struct {
	api         string
	argName     string
	hidden      func(ui.LayoutTree, string) (bool, bool)
	withVisible func(ui.LayoutTree, string, bool) (ui.LayoutTree, bool, bool, error)
}

var (
	paneVisibility = visibilityTarget{
		api:     "rune.pane.",
		argName: "name",
		hidden:  ui.LayoutTree.PaneHidden,
		withVisible: func(t ui.LayoutTree, name string, visible bool) (ui.LayoutTree, bool, bool, error) {
			updated, found, changed := t.WithPaneVisibility(name, visible)
			return updated, found, changed, nil
		},
	}
	regionVisibility = visibilityTarget{
		api:         "rune.ui.regions.",
		argName:     "id",
		hidden:      ui.LayoutTree.RegionHidden,
		withVisible: ui.LayoutTree.WithRegionVisibility,
	}
)

func (t visibilityTarget) key(c *script.Call, operation string) (string, error) {
	return nonEmptyStringArg(c, t.api+operation, t.argName)
}

func (e *Engine) setVisibility(target visibilityTarget, operation string, visible bool) script.GoFunc {
	return func(c *script.Call) error {
		key, err := target.key(c, operation)
		if err != nil {
			return err
		}
		updated, found, changed, err := target.withVisible(e.layout, key, visible)
		if err != nil {
			return failVisibility(c, target, operation, key, err)
		}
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
		updated, _, changed, err := target.withVisible(e.layout, key, hidden)
		if err != nil {
			return failVisibility(c, target, "toggle", key, err)
		}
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

func failVisibility(c *script.Call, target visibilityTarget, operation, key string, err error) error {
	if errors.Is(err, ui.ErrRegionContainsInput) {
		c.Return(nil, fmt.Sprintf("%s%s: region %q contains input and cannot be hidden", target.api, operation, key))
		return nil
	}
	return fail(c, err)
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
		"name": true, "title": true, "border": true, "align": true, "scroll_tail": true, "hidden": true,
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
		"border": true,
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

	if p.active[tbl.ID()] {
		return ui.LayoutNode{}, fmt.Errorf("%s contains a cycle", path)
	}
	p.active[tbl.ID()] = true
	defer delete(p.active, tbl.ID())

	nodeType, err := parseNonEmptyStringField(tbl.Field("type"), path+".type")
	if err != nil {
		return ui.LayoutNode{}, err
	}
	node := ui.LayoutNode{Type: nodeType}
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
		fieldPath := path + "." + field
		switch field {
		case "type":
			// already read above
		case "name":
			node.Name, fieldErr = parseNonEmptyStringField(v, fieldPath)
		case "id":
			node.ID, fieldErr = parseNonEmptyStringField(v, fieldPath)
		case "size":
			node.Size, fieldErr = parseNodeSize(v, fieldPath)
		case "min_size":
			var cells int
			if cells, fieldErr = parseIntegerValue(v, fieldPath, 0, ui.MaxLayoutCells); fieldErr == nil {
				node.MinSize = &cells
			}
		case "max_size":
			var cells int
			if cells, fieldErr = parseIntegerValue(v, fieldPath, 1, ui.MaxLayoutCells); fieldErr == nil {
				node.MaxSize = &cells
			}
		case "hidden":
			hasHidden = true
			node.Hidden, fieldErr = parseBoolField(v, fieldPath)
		case "gap":
			node.Gap, fieldErr = parseIntegerValue(v, fieldPath, 0, ui.MaxLayoutCells)
		case "dividers":
			node.Dividers, fieldErr = parseBoolField(v, fieldPath)
		case "children":
			childrenVal = v
		case "title":
			var title string
			if title, fieldErr = parseStringField(v, fieldPath); fieldErr == nil {
				node.Title = &title
			}
		case "border":
			var border string
			if border, fieldErr = parseStringField(v, fieldPath); fieldErr == nil {
				if node.Type == ui.LayoutTypeInput {
					node.InputBorder = ui.InputBorder(border)
				} else {
					node.Border = ui.PaneBorder(border)
				}
			}
		case "scroll_tail":
			node.ScrollTail, fieldErr = parseScrollTail(v, fieldPath)
		case "align":
			var align string
			if align, fieldErr = parseStringField(v, fieldPath); fieldErr == nil {
				node.Align = ui.PaneAlign(align)
			}
		case "char":
			node.SeparatorChar, fieldErr = parseStringField(v, fieldPath)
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
		children, err := p.parseChildren(childrenVal, path+".children", depth)
		if err != nil {
			return ui.LayoutNode{}, err
		}
		node.Children = children
	}

	return node, nil
}

func (p *layoutNodeParser) parseChildren(value script.Value, path string, depth int) ([]ui.LayoutNode, error) {
	if value.Kind() != script.KindTable {
		return nil, fmt.Errorf("%s must be an array, got %s", path, value.Kind())
	}
	items := value.Table()
	if err := validateLayoutArray(items, path); err != nil {
		return nil, err
	}
	count := items.Len()
	children := make([]ui.LayoutNode, 0, count)
	for i := 1; i <= count; i++ {
		item := items.Index(i)
		childPath := fmt.Sprintf("%s[%d]", path, i)
		if item.Kind() != script.KindTable {
			return nil, fmt.Errorf("%s must be a table, got %s", childPath, item.Kind())
		}
		child, err := p.parseTable(item.Table(), childPath, depth+1, false)
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	return children, nil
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

func parseNonEmptyStringField(value script.Value, path string) (string, error) {
	if value.Kind() != script.KindString || value.Str() == "" {
		return "", fmt.Errorf("%s must be a non-empty string, got %s", path, value.Kind())
	}
	return value.Str(), nil
}

func parseStringField(value script.Value, path string) (string, error) {
	if value.Kind() != script.KindString {
		return "", fmt.Errorf("%s must be a string, got %s", path, value.Kind())
	}
	return value.Str(), nil
}

func parseBoolField(value script.Value, path string) (bool, error) {
	if value.Kind() != script.KindBool {
		return false, fmt.Errorf("%s must be a boolean, got %s", path, value.Kind())
	}
	return value.Bool(), nil
}

// parseScrollTail accepts a size shorthand or a bounded size table.
// Only a bare zero disables the split.
func parseScrollTail(value script.Value, path string) (ui.ScrollTail, error) {
	var tail ui.ScrollTail
	if value.Kind() == script.KindNumber && value.Num() == 0 {
		return tail, nil
	}
	var err error
	if value.Kind() != script.KindTable {
		tail.Size, err = parseTailSize(value, path)
		return tail, err
	}
	value.Table().Each(func(k, v script.Value) bool {
		if k.Kind() != script.KindString {
			err = fmt.Errorf("%s field names must be strings, got %s", path, k.Kind())
			return false
		}
		switch field := k.Str(); field {
		case "size":
			tail.Size, err = parseTailSize(v, path+".size")
		case "min_size":
			tail.MinSize, err = parseIntegerValue(v, path+".min_size", 1, ui.MaxLayoutCells)
		case "max_size":
			tail.MaxSize, err = parseIntegerValue(v, path+".max_size", 1, ui.MaxLayoutCells)
		default:
			err = fmt.Errorf("%s has unknown field %q", path, field)
		}
		return err == nil
	})
	if err == nil && tail.Size.Kind == ui.LayoutSizeDefault {
		err = fmt.Errorf("%s.size is required", path)
	}
	return tail, err
}

func parseTailSize(value script.Value, path string) (ui.LayoutSize, error) {
	if value.Kind() != script.KindNumber && (value.Kind() != script.KindString || !strings.HasSuffix(value.Str(), "%")) {
		return ui.LayoutSize{}, fmt.Errorf("%s must be a row count or percentage", path)
	}
	return parseNodeSize(value, path)
}

func parseNodeSize(value script.Value, path string) (ui.LayoutSize, error) {
	switch value.Kind() {
	case script.KindString:
		size, err := parseLayoutSize(value.Str())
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

// parseLayoutSize parses root-tree size strings: "auto", positive fractional
// units such as "2fr", and integer percentages such as "30%". Fixed cell sizes
// are represented as numbers by the caller and constructed with ui.Cells;
// numeric strings are not accepted.
func parseLayoutSize(raw string) (ui.LayoutSize, error) {
	if raw == "auto" {
		return ui.AutoSize(), nil
	}
	if raw == "" || strings.TrimSpace(raw) != raw {
		return ui.LayoutSize{}, fmt.Errorf("invalid layout size %q", raw)
	}

	kind := ui.LayoutSizeDefault
	digits := ""
	limit := ui.MaxLayoutCells
	switch {
	case strings.HasSuffix(raw, "fr"):
		kind, digits = ui.LayoutSizeFraction, strings.TrimSuffix(raw, "fr")
	case strings.HasSuffix(raw, "%"):
		kind, digits, limit = ui.LayoutSizePercent, strings.TrimSuffix(raw, "%"), 100
	default:
		return ui.LayoutSize{}, fmt.Errorf("invalid layout size %q: expected auto, Nfr, or P%%", raw)
	}
	if digits == "" {
		return ui.LayoutSize{}, fmt.Errorf("invalid layout size %q", raw)
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return ui.LayoutSize{}, fmt.Errorf("invalid layout size %q: value must be a positive integer", raw)
		}
	}
	value, err := strconv.Atoi(digits)
	if err != nil || value < 1 || value > limit {
		return ui.LayoutSize{}, fmt.Errorf("invalid layout size %q: value must be between 1 and %d", raw, limit)
	}
	return ui.LayoutSize{Kind: kind, Value: value}, nil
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
