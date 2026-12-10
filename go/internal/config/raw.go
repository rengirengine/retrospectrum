package config

// The raw layer parses the SmokePing language (Config::Grammar) into a tree
// of sections without interpreting the variables. Each line of the language
// has one of the forms in this table.
//
//	*** Section ***          top-level section
//	+ Name / ++ Name ...     nested subsection (the number of '+' characters is its depth)
//	name = value             variable, continued on the next line when the line ends in \
//	cell "quoted cell" ...   table row (Database archives, Presentation ranges)
//	# comment                comment line ('#' inside a value is part of the value)
//	@include file            inclusion of a file, with a relative path resolved from the including file
//	@define NAME text        replacement of NAME with text in all following lines

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"retrospectrum/internal/suggest"
)

// rawVariable is a `name = value` line.
type rawVariable struct {
	Name     string
	Value    string // without the spaces around it
	Position Position
}

// rawRow is a line of a table, split into cells.
type rawRow struct {
	Cells    []string
	Position Position
}

// rawNode is a section or a subsection with its content.
type rawNode struct {
	Name      string
	Position  Position
	Variables []rawVariable
	Rows      []rawRow
	Children  []*rawNode
}

// rawConfiguration is the tree of a whole configuration, together with the
// files it was read from.
type rawConfiguration struct {
	Sections []*rawNode
	Files    []string
}

// The parser matches each line against these patterns after it has joined
// the continuation lines to it and replaced the @define names in it.
var (
	sectionLine    = regexp.MustCompile(`^\*\*\*\s*(.*?)\s*\*\*\*$`)
	subsectionLine = regexp.MustCompile(`^(\++)\s*(.*)$`)
	variableLine   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*=\s*(.*)$`)
)

// validSectionName matches the subsection names that contain only letters,
// digits, '-' and '_'.
var validSectionName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// knownSections are SmokePing's top-level sections.
var knownSections = []string{"General", "Database", "Presentation", "Probes", "Alerts", "Slaves", "Targets"}

// maximumIncludeDepth is how deeply @include directives may be nested.
const maximumIncludeDepth = 32

// textDefinition is an @define directive. The parser replaces name with
// replacement in the lines after it.
type textDefinition struct {
	name        string
	replacement string
}

// rawParser reads a file and the files it includes into a
// rawConfiguration. It collects all problems instead of stopping at the
// first one.
type rawParser struct {
	readFile      func(path string) ([]byte, error)
	definitions   []textDefinition // the @define directives read so far, in order
	includeStack  []string         // the files being read, outermost first
	configuration *rawConfiguration
	// sectionPath contains the open section at each depth, from the
	// top-level section at index 0 to the subsection being read.
	sectionPath []*rawNode
	diagnostics []Diagnostic
}

// parseRaw parses configuration text into a tree. The name is the file
// name in positions. Relative @include paths are resolved from its
// directory.
func parseRaw(name string, content []byte, readFile func(path string) ([]byte, error)) (*rawConfiguration, error) {
	parser := &rawParser{
		readFile:      readFile,
		configuration: &rawConfiguration{},
	}
	parser.parseFile(name, content)
	if len(parser.diagnostics) > 0 {
		return nil, &Error{Diagnostics: parser.diagnostics}
	}
	return parser.configuration, nil
}

// fail records a problem at position.
func (parser *rawParser) fail(position Position, format string, arguments ...any) {
	parser.diagnostics = append(parser.diagnostics, newDiagnostic(position, format, arguments...))
}

// parseFile reads the content of a file, line by line.
func (parser *rawParser) parseFile(name string, content []byte) {
	parser.configuration.Files = append(parser.configuration.Files, name)
	parser.includeStack = append(parser.includeStack, filepath.Clean(name))
	defer parser.leaveFile()

	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	lineIndex := 0
	for lineIndex < len(lines) {
		position := Position{File: name, Line: lineIndex + 1}
		trimmedLine := strings.TrimSpace(lines[lineIndex])
		if trimmedLine == "" || strings.HasPrefix(trimmedLine, "#") {
			lineIndex++
			continue
		}
		line, continuationCount, complete := joinContinuedLines(lines[lineIndex:])
		if !complete {
			parser.fail(position, "line continuation (\\) at the end of the file")
			return
		}
		parser.parseLine(strings.TrimSpace(line), position)
		lineIndex += 1 + continuationCount
	}
}

// leaveFile removes the file that parseFile has finished from the include
// stack.
func (parser *rawParser) leaveFile() {
	parser.includeStack = parser.includeStack[:len(parser.includeStack)-1]
}

// joinContinuedLines joins lines[0] with the lines after it for as long as
// the joined line ends in a backslash. It removes the backslashes together
// with the indentation of the following lines. It returns the joined line
// and the number of continuation lines, or false when the last line of the
// file ends in a backslash.
func joinContinuedLines(lines []string) (string, int, bool) {
	line := lines[0]
	continuationCount := 0
	for {
		head := strings.TrimRight(line, " \t")
		if !strings.HasSuffix(head, `\`) {
			return line, continuationCount, true
		}
		if continuationCount+1 >= len(lines) {
			return "", 0, false
		}
		continuationCount++
		line = head[:len(head)-1] + strings.TrimLeft(lines[continuationCount], " \t")
	}
}

// parseLine parses one line whose continuations are already joined and
// whose surrounding spaces are already removed.
func (parser *rawParser) parseLine(text string, position Position) {
	if strings.HasPrefix(text, "@define") {
		parser.define(text, position)
		return
	}
	for _, definition := range parser.definitions {
		text = strings.ReplaceAll(text, definition.name, definition.replacement)
	}
	switch {
	case strings.HasPrefix(text, "@include"):
		parser.include(strings.TrimSpace(strings.TrimPrefix(text, "@include")), position)
	case strings.HasPrefix(text, "@"):
		parser.fail(position, "unknown directive %q (only @include and @define exist)", strings.Fields(text)[0])
	case sectionLine.MatchString(text):
		parser.openSection(sectionLine.FindStringSubmatch(text)[1], position)
	case subsectionLine.MatchString(text):
		match := subsectionLine.FindStringSubmatch(text)
		parser.openSubsection(len(match[1]), strings.TrimSpace(match[2]), position)
	case variableLine.MatchString(text):
		match := variableLine.FindStringSubmatch(text)
		parser.addVariable(match[1], strings.TrimSpace(match[2]), position)
	default:
		parser.addRow(text, position)
	}
}

// define parses an `@define NAME text` line.
func (parser *rawParser) define(text string, position Position) {
	fields := strings.SplitN(strings.TrimSpace(strings.TrimPrefix(text, "@define")), " ", 2)
	if len(fields) != 2 || fields[0] == "" {
		parser.fail(position, "@define requires a name and a replacement text, as in `@define NAME text`")
		return
	}
	definition := textDefinition{
		name:        fields[0],
		replacement: strings.TrimSpace(fields[1]),
	}
	parser.definitions = append(parser.definitions, definition)
}

// addVariable adds a variable to the section being read.
func (parser *rawParser) addVariable(name string, value string, position Position) {
	if len(parser.sectionPath) == 0 {
		parser.fail(position, "variable %q outside of any *** section ***", name)
		return
	}
	node := parser.sectionPath[len(parser.sectionPath)-1]
	variable := rawVariable{
		Name:     name,
		Value:    value,
		Position: position,
	}
	node.Variables = append(node.Variables, variable)
}

// addRow adds a table line to the section being read.
func (parser *rawParser) addRow(text string, position Position) {
	cells, err := splitTableCells(text)
	if err != nil {
		parser.fail(position, "%v", err)
		return
	}
	if len(parser.sectionPath) == 0 {
		parser.fail(position, "line %q outside of any *** section ***", text)
		return
	}
	node := parser.sectionPath[len(parser.sectionPath)-1]
	row := rawRow{
		Cells:    cells,
		Position: position,
	}
	node.Rows = append(node.Rows, row)
}

// include reads the file of an `@include file` line. Relative paths are
// resolved from the directory of the including file.
func (parser *rawParser) include(includedPath string, position Position) {
	if includedPath == "" {
		parser.fail(position, "@include requires a file name")
		return
	}
	if !filepath.IsAbs(includedPath) {
		includedPath = filepath.Join(filepath.Dir(position.File), includedPath)
	}
	cleanPath := filepath.Clean(includedPath)
	if slices.Contains(parser.includeStack, cleanPath) {
		parser.fail(position, "%s includes itself (the include chain is %s, %s)",
			cleanPath, strings.Join(parser.includeStack, ", "), cleanPath)
		return
	}
	if len(parser.includeStack) > maximumIncludeDepth {
		parser.fail(position, "includes are nested more than %d levels deep", maximumIncludeDepth)
		return
	}
	content, err := parser.readFile(includedPath)
	if err != nil {
		parser.fail(position, "cannot read the included file %s: %v", includedPath, err)
		return
	}
	parser.parseFile(includedPath, content)
}

// openSection starts a *** section ***.
func (parser *rawParser) openSection(name string, position Position) {
	if !slices.Contains(knownSections, name) {
		parser.fail(position, "unknown section %q%s (the known sections are %s)",
			name, suggest.DidYouMean(name, knownSections), strings.Join(knownSections, ", "))
		parser.sectionPath = nil
		return
	}
	for _, section := range parser.configuration.Sections {
		if section.Name == name {
			parser.fail(position, "section %s appears twice (first at %v)", name, section.Position)
			parser.sectionPath = nil
			return
		}
	}
	section := &rawNode{
		Name:     name,
		Position: position,
	}
	parser.configuration.Sections = append(parser.configuration.Sections, section)
	parser.sectionPath = []*rawNode{section}
}

// openSubsection starts a subsection at depth. The depth is 1 for +, 2 for
// ++ and so on.
func (parser *rawParser) openSubsection(depth int, name string, position Position) {
	if len(parser.sectionPath) == 0 {
		parser.fail(position, "subsection %q outside of any *** section ***", name)
		return
	}
	if name == "" {
		parser.fail(position, "subsection without a name")
		return
	}
	if !validSectionName.MatchString(name) {
		parser.fail(position, "section name %q may only contain letters, digits, '-' and '_'", name)
		return
	}
	currentDepth := len(parser.sectionPath) - 1
	if depth > currentDepth+1 {
		parser.fail(position, "%q is nested %d levels deeper than its parent (use %s)",
			strings.Repeat("+", depth)+" "+name, depth-currentDepth, strings.Repeat("+", currentDepth+1))
		return
	}
	parent := parser.sectionPath[depth-1]
	for _, sibling := range parent.Children {
		if sibling.Name == name {
			parser.fail(position, "section %q already exists at %v", name, sibling.Position)
			return
		}
	}
	node := &rawNode{
		Name:     name,
		Position: position,
	}
	parent.Children = append(parent.Children, node)
	parser.sectionPath = append(parser.sectionPath[:depth], node)
}

// splitTableCells splits a table row into cells. Spaces or tabs separate the
// cells. Text in "double quotes" or 'single quotes' may contain spaces.
// Backslashes escape the byte that follows them inside double quotes and
// outside of quotes.
func splitTableCells(line string) ([]string, error) {
	var cells []string
	i := 0
	for {
		for i < len(line) && isCellSeparator(line[i]) {
			i++
		}
		if i >= len(line) {
			return cells, nil
		}
		var cell strings.Builder
		for i < len(line) && !isCellSeparator(line[i]) {
			var err error
			switch line[i] {
			case '"':
				i, err = readDoubleQuoted(line, i, &cell)
			case '\'':
				i, err = readSingleQuoted(line, i, &cell)
			case '\\':
				i = readEscaped(line, i, &cell)
			default:
				cell.WriteByte(line[i])
				i++
			}
			if err != nil {
				return nil, err
			}
		}
		cells = append(cells, cell.String())
	}
}

// isCellSeparator returns true if character is a space or a tab, the two
// separators of table cells.
func isCellSeparator(character byte) bool {
	return character == ' ' || character == '\t'
}

// readDoubleQuoted copies the double-quoted text that starts at line[start]
// into cell, without the quotes and without the backslashes of escapes. It
// returns the index after the closing quote.
func readDoubleQuoted(line string, start int, cell *strings.Builder) (int, error) {
	i := start + 1
	for i < len(line) {
		if line[i] == '\\' && i+1 < len(line) {
			cell.WriteByte(line[i+1])
			i += 2
			continue
		}
		if line[i] == '"' {
			return i + 1, nil
		}
		cell.WriteByte(line[i])
		i++
	}
	return 0, fmt.Errorf("unterminated \" quote in %q", line)
}

// readSingleQuoted copies the single-quoted text that starts at line[start]
// into cell, without the quotes. It returns the index after the closing
// quote.
func readSingleQuoted(line string, start int, cell *strings.Builder) (int, error) {
	quotedLength := strings.IndexByte(line[start+1:], '\'')
	if quotedLength < 0 {
		return 0, fmt.Errorf("unterminated ' quote in %q", line)
	}
	cell.WriteString(line[start+1 : start+1+quotedLength])
	return start + 1 + quotedLength + 1, nil
}

// readEscaped copies the byte after the backslash at line[start] into
// cell. It copies the backslash itself at the end of the line. It returns
// the index after the escape.
func readEscaped(line string, start int, cell *strings.Builder) int {
	if start+1 < len(line) {
		cell.WriteByte(line[start+1])
		return start + 2
	}
	cell.WriteByte('\\')
	return start + 1
}
