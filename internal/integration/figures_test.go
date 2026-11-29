//go:build integration && anydoc

package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"net/http"
	"strings"
	"testing"
)

// TestADocxStoresItsKeptFiguresAndServesThem is the end-to-end Figures path:
// a docx carries one large PNG and one tiny one, ingest keeps only the large
// one, the Chunk cites it and the route serves its exact bytes to a reader.
func TestADocxStoresItsKeptFiguresAndServesThem(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	large := noisyPNG(t, 200, 200)
	tiny := onePixelPNG()
	if len(large) <= 2048 || len(tiny) >= 2048 {
		t.Fatalf("test images are %d and %d bytes, want one over and one under the 2048-byte floor",
			len(large), len(tiny))
	}

	id := tr.uploadBytes(t, alice, "figures.docx", figuresDocx(t, large, tiny))
	if doc := tr.waitForIngest(t, alice, id); doc.ParseStatus != "completed" {
		t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}

	ctx := context.Background()
	var rows int
	if err := tr.pgConn(t).QueryRow(ctx, "SELECT count(*) FROM figures WHERE document_id = $1", id).Scan(&rows); err != nil {
		t.Fatalf("count figures: %v", err)
	}
	if rows != 1 {
		t.Fatalf("figures holds %d rows, want only the large image", rows)
	}
	var figureID, mediaType string
	var size int64
	if err := tr.pgConn(t).QueryRow(ctx,
		"SELECT id, media_type, size_bytes FROM figures WHERE document_id = $1", id).
		Scan(&figureID, &mediaType, &size); err != nil {
		t.Fatalf("read the Figure row: %v", err)
	}
	if mediaType != "image/png" || size != int64(len(large)) {
		t.Errorf("Figure media type and size = %q, %d; want image/png and the large image's %d bytes",
			mediaType, size, len(large))
	}

	// Alice, who uploaded it, reads the exact bytes through the API.
	resp := tr.get(t, "/documents/"+id+"/figures/"+figureID, alice)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET figure = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", got)
	}
	if got := resp.Header.Get("Content-Disposition"); got != "inline" {
		t.Errorf("Content-Disposition = %q, want inline for a PNG", got)
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	var served bytes.Buffer
	if _, err := served.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read the served Figure: %v", err)
	}
	if !bytes.Equal(served.Bytes(), large) {
		t.Errorf("served %d bytes, want the uploaded image's %d", served.Len(), len(large))
	}

	// The Chunk text cites the kept Figure and keeps the skipped image's alt
	// text, so the citation says which image it was.
	text := tr.chunkTextViaAPI(t, alice, id)
	if got := strings.Count(text, "figure:"); got != 1 {
		t.Errorf("Chunk text cites %d Figures, want the one kept image: %q", got, text)
	}
	if got := strings.Count(text, "]()"); got != 1 {
		t.Errorf("Chunk text has %d skipped image links, want the tiny image's: %q", got, text)
	}
	if strings.Contains(text, "images/") {
		t.Errorf("Chunk text still carries the parser's image path: %q", text)
	}

	// Bob is not on the Access List, so the same 404 an unknown Figure
	// answers is what he gets.
	bob := tr.principalKey(t, "bob")
	if resp := tr.get(t, "/documents/"+id+"/figures/"+figureID, bob); resp.StatusCode != http.StatusNotFound {
		t.Errorf("bob GET the Figure = %d, want 404", resp.StatusCode)
	}
}

// chunkTextViaAPI returns every stored Chunk of documentID's content, read
// through GET /chunks/{id} as key.
func (tr *trelis) chunkTextViaAPI(t *testing.T, key, documentID string) string {
	t.Helper()
	rows, err := tr.pgConn(t).Query(context.Background(),
		"SELECT id FROM chunks WHERE document_id = $1 ORDER BY seq", documentID)
	if err != nil {
		t.Fatalf("select Chunk IDs: %v", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 {
		t.Fatal("the Document has no Chunks")
	}

	var text strings.Builder
	for _, id := range ids {
		resp := tr.get(t, "/chunks/"+id, key)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /chunks/%s = %d, want 200", id, resp.StatusCode)
		}
		var out struct {
			Data struct {
				Content string `json:"content"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode Chunk %s: %v", id, err)
		}
		text.WriteString(out.Data.Content)
		text.WriteString("\n")
	}
	return text.String()
}

// figuresDocx builds a docx with a heading and two embedded PNGs, the first
// carrying "Big chart" as its alternative text and the second "tiny logo".
// It follows the container the anydoc converter tests build by hand.
func figuresDocx(t *testing.T, large, tiny []byte) []byte {
	t.Helper()
	parts := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="UTF-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Default Extension="png" ContentType="image/png"/>
  <Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
  <Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>
</Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>`,
		"word/styles.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:style w:type="paragraph" w:styleId="Heading1">
    <w:name w:val="heading 1"/>
    <w:pPr><w:outlineLvl w:val="0"/></w:pPr>
  </w:style>
</w:styles>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
  <Relationship Id="rId10" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/>
  <Relationship Id="rId11" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image2.png"/>
</Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
            xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
            xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"
            xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
            xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">
  <w:body>
    <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Quarterly report</w:t></w:r></w:p>
    <w:p><w:r><w:t>Widgets shipped on time.</w:t></w:r></w:p>
    <w:p><w:r><w:drawing><wp:inline><wp:docPr id="1" name="Chart" descr="Big chart"/>
      <a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">
        <pic:pic><pic:nvPicPr><pic:cNvPr id="1" name="Chart"/><pic:cNvPicPr/></pic:nvPicPr>
          <pic:blipFill><a:blip r:embed="rId10"/></pic:blipFill>
          <pic:spPr/></pic:pic>
      </a:graphicData></a:graphic>
    </wp:inline></w:drawing></w:r></w:p>
    <w:p><w:r><w:drawing><wp:inline><wp:docPr id="2" name="Logo" descr="tiny logo"/>
      <a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">
        <pic:pic><pic:nvPicPr><pic:cNvPr id="2" name="Logo"/><pic:cNvPicPr/></pic:nvPicPr>
          <pic:blipFill><a:blip r:embed="rId11"/></pic:blipFill>
          <pic:spPr/></pic:pic>
      </a:graphicData></a:graphic>
    </wp:inline></w:drawing></w:r></w:p>
    <w:p><w:r><w:t>Closing remarks.</w:t></w:r></w:p>
  </w:body>
</w:document>`,
	}

	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	for name, content := range parts {
		writer, err := archive.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := writer.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	for name, content := range map[string][]byte{"word/media/image1.png": large, "word/media/image2.png": tiny} {
		writer, err := archive.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := writer.Write(content); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatalf("close docx: %v", err)
	}
	return buf.Bytes()
}

// noisyPNG encodes a w by h PNG of deterministic noise, so the bytes compress
// far less than a blank image and clear the Figures byte floor.
func noisyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewSource(1))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(rng.Intn(256)),
				G: uint8(rng.Intn(256)),
				B: uint8(rng.Intn(256)),
				A: 0xff,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode %dx%d png: %v", w, h, err)
	}
	return buf.Bytes()
}

// onePixelPNG is a 1x1 transparent PNG, too small on both sides and in bytes
// to become a Figure.
func onePixelPNG() []byte {
	return []byte{
		0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
		0x00, 0x00, 0x00, 0x0a, 'I', 'D', 'A', 'T',
		0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00, 0x01,
		0x0d, 0x0a, 0x2d, 0xb4,
		0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82,
	}
}
