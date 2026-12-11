package chart

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

// svgElement is an element of an SVG document, with its attributes and the
// text of the element and of its children.
type svgElement struct {
	name       string
	attributes map[string]string
	text       string
}

// parseSVG returns the elements of an SVG document in the order of their
// start tags. It fails the test when the document is not well-formed.
func parseSVG(t *testing.T, document []byte) []svgElement {
	t.Helper()
	decoder := xml.NewDecoder(bytes.NewReader(document))
	var elements []svgElement
	var openIndexes []int
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return elements
		}
		if err != nil {
			t.Fatalf("SVG is not well-formed XML: %v", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			attributes := map[string]string{}
			for _, attribute := range token.Attr {
				attributes[attribute.Name.Local] = attribute.Value
			}
			elements = append(elements, svgElement{name: token.Name.Local, attributes: attributes})
			openIndexes = append(openIndexes, len(elements)-1)
		case xml.EndElement:
			openIndexes = openIndexes[:len(openIndexes)-1]
		case xml.CharData:
			for _, index := range openIndexes {
				elements[index].text += string(token)
			}
		}
	}
}

// svgTexts returns the texts of the text elements whose classes contain a
// class, in the order of the document.
func svgTexts(elements []svgElement, class string) []string {
	var texts []string
	for _, element := range elements {
		if element.name == "text" && slices.Contains(strings.Fields(element.attributes["class"]), class) {
			texts = append(texts, element.text)
		}
	}
	return texts
}

func TestSVGChart(t *testing.T) {
	var out bytes.Buffer
	options := SVGOptions{Title: "A <&> B", Host: "1.1.1.1", ProbeName: "FPing", ProbeStepSeconds: 300, Width: 600, Height: 200, Location: time.UTC}
	if err := RenderSVG(&out, syntheticSeries(), options); err != nil {
		t.Fatal(err)
	}
	elements := parseSVG(t, out.Bytes())
	grays := map[string]int{}
	medianColors := map[string]bool{}
	for _, element := range elements {
		switch element.attributes["class"] {
		case "smoke":
			grays[element.attributes["fill"]]++
		case "median":
			medianColors[element.attributes["stroke"]] = true
		}
	}
	// The chart has 5 bands for 10 pings. Their gray levels
	// int(190/5*(5-i))+50 for i from 1 to 5 are 202, 164, 126, 88 and 50,
	// from the outermost band to the innermost.
	for _, gray := range []string{"#cacaca", "#a4a4a4", "#7e7e7e", "#585858", "#323232"} {
		if grays[gray] == 0 {
			t.Errorf("no smoke band in %s (bands: %v)", gray, grays)
		}
	}
	if !medianColors["#26ff00"] || !medianColors["#5e00ff"] {
		t.Errorf("median colors %v: want green for no loss and the 3-lost color", medianColors)
	}
	if !strings.Contains(out.String(), "A &lt;&amp;&gt; B") {
		t.Fatal("title must be escaped")
	}
	if got := svgTexts(elements, "subtitle"); !slices.Equal(got, []string{"Round-trip times to 1.1.1.1 in ms, Tue Nov 14 2023 22:13 to 23:13 UTC"}) {
		t.Errorf("subtitle %q", got)
	}
	// The ticks fall every 10 minutes, as the terminal chart would place
	// them in 100 columns.
	quietTexts := svgTexts(elements, "quiet")
	for _, time := range []string{"22:20", "22:30", "22:40", "22:50", "23:00", "23:10"} {
		if !slices.Contains(quietTexts, time) {
			t.Errorf("SVG lacks the time %s in %q", time, quietTexts)
		}
	}
	// A round fills 5 columns of 10 pixels, and it is marked once.
	if got := svgTexts(elements, "mark"); !slices.Equal(got, []string{"×", "3", "3", "3"}) {
		t.Errorf("lost pings %q, want a cross for round 5 and 3 for rounds 9 to 11", got)
	}
	if !strings.Contains(out.String(), ">33.0 ms</text>") {
		t.Errorf("SVG lacks the latest median")
	}
	caption := strings.Join(svgTexts(elements, "caption"), " ")
	for _, want := range []string{
		"The recorded medians averaged 20.4 ms, with a standard deviation of 8.25 ms.",
		"The gray bands show the spread of ping times in each round. The darkest bands are closest to the median.",
		"Green indicates zero loss.",
		"The probe sends 10 FPing pings every 5 minutes. The chart has data for 11 of 12 rounds.",
	} {
		if !strings.Contains(caption, want) {
			t.Errorf("caption lacks %q:\n%s", want, caption)
		}
	}
}
