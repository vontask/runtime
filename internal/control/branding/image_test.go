package branding

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"testing"

	"github.com/vontask/runtime/internal/control/fault"
)

func testPNG(t *testing.T, width int, height int) []byte {
	t.Helper()

	canvas := image.NewRGBA(image.Rect(0, 0, width, height))

	canvas.Set(0, 0, color.RGBA{R: 0, G: 127, B: 255, A: 255})

	var buffer bytes.Buffer

	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatal(err)
	}

	return buffer.Bytes()
}

func testWebP(width int, height int) []byte {
	payload := make([]byte, 5)
	payload[0] = 0x2f

	bits := uint32(width-1) | uint32(height-1)<<14

	binary.LittleEndian.PutUint32(payload[1:5], bits)

	var buffer bytes.Buffer

	buffer.WriteString("RIFF")
	_ = binary.Write(&buffer, binary.LittleEndian, uint32(4+8+len(payload)+1))
	buffer.WriteString("WEBP")
	buffer.WriteString("VP8L")
	_ = binary.Write(&buffer, binary.LittleEndian, uint32(len(payload)))
	buffer.Write(payload)
	buffer.WriteByte(0)

	return buffer.Bytes()
}

func testICO(width byte, height byte) []byte {
	content := make([]byte, 22+4)
	binary.LittleEndian.PutUint16(content[2:4], 1)
	binary.LittleEndian.PutUint16(content[4:6], 1)
	content[6] = width
	content[7] = height
	binary.LittleEndian.PutUint16(content[10:12], 1)
	binary.LittleEndian.PutUint16(content[12:14], 32)
	binary.LittleEndian.PutUint32(content[14:18], 4)
	binary.LittleEndian.PutUint32(content[18:22], 22)

	return content
}

func requireCode(t *testing.T, err error, status int, code string) {
	t.Helper()

	var failure *fault.Error

	if !errors.As(err, &failure) || failure.Status != status || failure.Code != code {
		t.Fatalf("got %v, want %d %s", err, status, code)
	}
}

func TestInspectImageRecognisesEachFormatByContent(t *testing.T) {
	valid := map[string]struct {
		content     []byte
		contentType string
		width       int
		height      int
	}{
		"png":                       {testPNG(t, 32, 16), contentPNG, 32, 16},
		"webp":                      {testWebP(48, 24), contentWebP, 48, 24},
		"ico":                       {testICO(32, 32), contentICO, 32, 32},
		"ico with the largest side": {testICO(0, 0), contentICO, 256, 256},
		"svg with viewBox": {
			[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><path d="M0 0h1v1z"/></svg>`),
			contentSVG, 32, 32,
		},
		"svg with width and height": {
			[]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64px" height="32"><defs><linearGradient id="a"/></defs><rect fill="url(#a)"/></svg>`),
			contentSVG, 64, 32,
		},
		"svg with a local reference": {
			[]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32"><use href="#a"/></svg>`),
			contentSVG, 32, 32,
		},
	}

	for name, scene := range valid {
		t.Run(name, func(t *testing.T) {
			image, err := inspectImage(scene.content)

			if err != nil {
				t.Fatal(err)
			}

			if image.contentType != scene.contentType || image.width != scene.width || image.height != scene.height {
				t.Fatalf("got %s %dx%d", image.contentType, image.width, image.height)
			}

			if len(image.digest) != 64 {
				t.Fatalf("digest %q", image.digest)
			}
		})
	}
}

func TestInspectImageRefusesWhatItCannotVerify(t *testing.T) {
	oversized := make([]byte, maxImageBytes+1)

	cases := map[string]struct {
		content []byte
		status  int
		code    string
	}{
		"empty":                  {nil, http.StatusUnprocessableEntity, "branding_image_refused"},
		"plain text":             {[]byte("not an image"), http.StatusUnprocessableEntity, "branding_image_refused"},
		"truncated png":          {testPNG(t, 16, 16)[:20], http.StatusUnprocessableEntity, "branding_image_refused"},
		"wide png":               {testPNG(t, 2049, 1), http.StatusUnprocessableEntity, "branding_image_refused"},
		"truncated webp":         {testWebP(32, 32)[:16], http.StatusUnprocessableEntity, "branding_image_refused"},
		"wide webp":              {testWebP(2049, 32), http.StatusUnprocessableEntity, "branding_image_refused"},
		"damaged ico":            {append(testICO(32, 32)[:22], 1, 2), http.StatusUnprocessableEntity, "branding_image_refused"},
		"oversized":              {oversized, http.StatusRequestEntityTooLarge, "branding_image_too_large"},
		"svg without dimensions": {[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><rect/></svg>`), http.StatusUnprocessableEntity, "branding_image_refused"},
		"wide svg":               {[]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 3000 32"/>`), http.StatusUnprocessableEntity, "branding_image_refused"},
		"not svg":                {[]byte(`<html><body/></html>`), http.StatusUnprocessableEntity, "branding_image_refused"},
	}

	for name, scene := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := inspectImage(scene.content)
			requireCode(t, err, scene.status, scene.code)
		})
	}
}

func TestInspectSVGRefusesActiveContent(t *testing.T) {
	cases := map[string]struct {
		content string
		message string
	}{
		"script element": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><script>alert(1)</script></svg>`,
			"scripts",
		},
		"event handler": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" onload="alert(1)"/>`,
			"event handlers",
		},
		"animation event handler": {
			`<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32"><rect onbegin="alert(1)"/></svg>`,
			"event handlers",
		},
		"foreignObject": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><foreignObject><div/></foreignObject></svg>`,
			"foreignObject",
		},
		"external href": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><image href="https://example.com/a.png"/></svg>`,
			"external references",
		},
		"external xlink": {
			`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" viewBox="0 0 32 32"><use xlink:href="https://example.com/a.svg#x"/></svg>`,
			"external references",
		},
		"relative href": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><image href="other.png"/></svg>`,
			"external references",
		},
		"javascript link": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><a href="javascript:alert(1)"/></svg>`,
			"scripts",
		},
		"style import": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><style>@import "https://example.com/a.css";</style></svg>`,
			"import external style sheets",
		},
		"style external url": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><style>rect { fill: url(https://example.com/a.svg#x); }</style></svg>`,
			"external references",
		},
		"attribute external url": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect fill="url(http://example.com/a.svg#x)"/></svg>`,
			"external references",
		},
		"document type": {
			`<!DOCTYPE svg [<!ENTITY x "y">]><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32">&x;</svg>`,
			"document type declarations",
		},
		"external style sheet": {
			`<?xml-stylesheet href="https://example.com/a.css"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"/>`,
			"external references",
		},
		"iframe": {
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><iframe/></svg>`,
			"active content",
		},
	}

	for name, scene := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := inspectImage([]byte(scene.content))

			var failure *fault.Error

			if !errors.As(err, &failure) || failure.Code != "branding_image_refused" {
				t.Fatalf("got %v", err)
			}

			if !strings.Contains(failure.Message, scene.message) {
				t.Fatalf("message %q does not mention %q", failure.Message, scene.message)
			}
		})
	}
}
