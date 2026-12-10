package config

// FuzzRawGrammarRoundTrip in config_test.go checks that raw trees do not
// change when they are written in the configuration language and read
// again. This file contains the code that writes a tree and compares two
// trees.

import (
	"fmt"
	"slices"
	"strings"
)

// format returns the text of the tree in the configuration language.
func (configuration *rawConfiguration) format() string {
	var text strings.Builder
	for _, section := range configuration.Sections {
		formatNode(&text, section, 0)
	}
	return text.String()
}

// formatNode writes a node and all nodes below it. The depth of the node is
// 0 for *** sections ***, 1 for +, 2 for ++ and so on.
func formatNode(text *strings.Builder, node *rawNode, depth int) {
	if depth == 0 {
		fmt.Fprintf(text, "*** %s ***\n", node.Name)
	} else {
		fmt.Fprintf(text, "%s %s\n", strings.Repeat("+", depth), node.Name)
	}
	for _, variable := range node.Variables {
		fmt.Fprintf(text, "%s = %s\n", variable.Name, variable.Value)
	}
	for _, row := range node.Rows {
		var quotedCells []string
		for _, cell := range row.Cells {
			quotedCells = append(quotedCells, quoteCell(cell))
		}
		text.WriteString(strings.Join(quotedCells, " ") + "\n")
	}
	for _, child := range node.Children {
		formatNode(text, child, depth+1)
	}
}

// quoteCell quotes a table cell, when necessary, so that splitTableCells
// reads the same cell.
func quoteCell(cell string) string {
	if cell != "" && !strings.ContainsAny(cell, " \t\"'\\=") && !strings.ContainsAny(cell[:1], "#@+*") {
		return cell
	}
	escaper := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + escaper.Replace(cell) + `"`
}

// equalIgnoringPositions returns true if two trees have the same content,
// regardless of where it was written.
func (configuration *rawConfiguration) equalIgnoringPositions(other *rawConfiguration) bool {
	if len(configuration.Sections) != len(other.Sections) {
		return false
	}
	for index := range configuration.Sections {
		if !nodesEqualIgnoringPositions(configuration.Sections[index], other.Sections[index]) {
			return false
		}
	}
	return true
}

// nodesEqualIgnoringPositions returns true if two nodes and all nodes below
// them have the same content, regardless of where they were written.
func nodesEqualIgnoringPositions(node *rawNode, otherNode *rawNode) bool {
	isSameShape := node.Name == otherNode.Name &&
		len(node.Variables) == len(otherNode.Variables) &&
		len(node.Rows) == len(otherNode.Rows) &&
		len(node.Children) == len(otherNode.Children)
	if !isSameShape {
		return false
	}
	for index := range node.Variables {
		variable := node.Variables[index]
		otherVariable := otherNode.Variables[index]
		if variable.Name != otherVariable.Name || variable.Value != otherVariable.Value {
			return false
		}
	}
	for index := range node.Rows {
		if !slices.Equal(node.Rows[index].Cells, otherNode.Rows[index].Cells) {
			return false
		}
	}
	for index := range node.Children {
		if !nodesEqualIgnoringPositions(node.Children[index], otherNode.Children[index]) {
			return false
		}
	}
	return true
}
