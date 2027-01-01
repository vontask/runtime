package branding

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"image/png"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/control/fault"
)

const (
	// maxImageBytes is the largest branding image that Runtime accepts.
	maxImageBytes = 512 << 10

	// maxImageSide is the largest width or height of a branding image.
	maxImageSide = 2048

	contentPNG  = "image/png"
	contentWebP = "image/webp"
	contentSVG  = "image/svg+xml"
	contentICO  = "image/x-icon"
)

// storedImage is an image that passed every check and is ready to store.
type storedImage struct {
	content     []byte
	contentType string
	digest      string
	width       int
	height      int
}

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

func refuseImage(message string) error {
	return fault.Unprocessable("branding_image_refused", message)
}

func tooLargeImage() error {
	return fault.New(http.StatusRequestEntityTooLarge, "branding_image_too_large", "The image is larger than 512 KiB.")
}

// inspectImage recognises an image by its content and checks its format, dimensions, and safety.
func inspectImage(content []byte) (storedImage, error) {
	if len(content) == 0 {
		return storedImage{}, refuseImage("The image is empty.")
	}

	if len(content) > maxImageBytes {
		return storedImage{}, tooLargeImage()
	}

	var (
		contentType string
		width       int
		height      int
		err         error
	)

	switch {
	case bytes.HasPrefix(content, pngSignature):
		contentType, width, height, err = inspectPNG(content)
	case len(content) >= 12 && string(content[0:4]) == "RIFF" && string(content[8:12]) == "WEBP":
		contentType, width, height, err = inspectWebP(content)
	case len(content) >= 4 && bytes.Equal(content[0:4], []byte{0, 0, 1, 0}):
		contentType, width, height, err = inspectICO(content)
	default:
		contentType, width, height, err = inspectSVG(content)
	}

	if err != nil {
		return storedImage{}, err
	}

	sum := sha256.Sum256(content)

	return storedImage{
		content:     content,
		contentType: contentType,
		digest:      hex.EncodeToString(sum[:]),
		width:       width,
		height:      height,
	}, nil
}

func checkBounds(width int, height int) error {
	if width < 1 || height < 1 || width > maxImageSide || height > maxImageSide {
		return refuseImage("The image must be between 1 and 2048 pixels on each side.")
	}

	return nil
}

func inspectPNG(content []byte) (string, int, int, error) {
	config, err := png.DecodeConfig(bytes.NewReader(content))

	if err != nil {
		return "", 0, 0, refuseImage("The PNG image is damaged or incomplete.")
	}

	if err := checkBounds(config.Width, config.Height); err != nil {
		return "", 0, 0, err
	}

	if _, err := png.Decode(bytes.NewReader(content)); err != nil {
		return "", 0, 0, refuseImage("The PNG image is damaged or incomplete.")
	}

	return contentPNG, config.Width, config.Height, nil
}

func inspectWebP(content []byte) (string, int, int, error) {
	const header = 12

	width, height := 0, 0
	found := false

	for offset := header; offset+8 <= len(content); {
		fourcc := string(content[offset : offset+4])
		size := int(binary.LittleEndian.Uint32(content[offset+4 : offset+8]))

		if size < 0 || offset+8+size > len(content) {
			return "", 0, 0, refuseImage("The WebP image is damaged or incomplete.")
		}

		payload := content[offset+8 : offset+8+size]

		switch fourcc {
		case "VP8X":
			if len(payload) < 10 {
				return "", 0, 0, refuseImage("The WebP image is damaged or incomplete.")
			}

			width = read24(payload[4:7]) + 1
			height = read24(payload[7:10]) + 1
			found = true
		case "VP8 ":
			if len(payload) < 10 || !bytes.Equal(payload[3:6], []byte{0x9d, 0x01, 0x2a}) {
				return "", 0, 0, refuseImage("The WebP image is damaged or incomplete.")
			}

			if !found {
				width = int(binary.LittleEndian.Uint16(payload[6:8]) & 0x3fff)
				height = int(binary.LittleEndian.Uint16(payload[8:10]) & 0x3fff)
				found = true
			}
		case "VP8L":
			if len(payload) < 5 || payload[0] != 0x2f {
				return "", 0, 0, refuseImage("The WebP image is damaged or incomplete.")
			}

			if !found {
				bits := binary.LittleEndian.Uint32(payload[1:5])
				width = int(bits&0x3fff) + 1
				height = int((bits>>14)&0x3fff) + 1
				found = true
			}
		}

		offset += 8 + size + size&1
	}

	if !found {
		return "", 0, 0, refuseImage("The WebP image is damaged or incomplete.")
	}

	if err := checkBounds(width, height); err != nil {
		return "", 0, 0, err
	}

	return contentWebP, width, height, nil
}

func read24(content []byte) int {
	return int(content[0]) | int(content[1])<<8 | int(content[2])<<16
}

func inspectICO(content []byte) (string, int, int, error) {
	if len(content) < 6 || binary.LittleEndian.Uint16(content[0:2]) != 0 || binary.LittleEndian.Uint16(content[2:4]) != 1 {
		return "", 0, 0, refuseImage("The ICO image is damaged or incomplete.")
	}

	count := int(binary.LittleEndian.Uint16(content[4:6]))

	if count < 1 || count > 64 || len(content) < 6+16*count {
		return "", 0, 0, refuseImage("The ICO image is damaged or incomplete.")
	}

	width, height := 0, 0

	for index := range count {
		entry := content[6+index*16 : 6+index*16+16]
		sideWidth, sideHeight := int(entry[0]), int(entry[1])

		if sideWidth == 0 {
			sideWidth = 256
		}

		if sideHeight == 0 {
			sideHeight = 256
		}

		if sideWidth < 1 || sideHeight < 1 || sideWidth > 256 || sideHeight > 256 {
			return "", 0, 0, refuseImage("An ICO image can be at most 256 pixels on each side.")
		}

		size := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))

		if size < 1 || offset < 6+16*count || offset+size > len(content) {
			return "", 0, 0, refuseImage("The ICO image is damaged or incomplete.")
		}

		if index == 0 {
			width, height = sideWidth, sideHeight
		}
	}

	return contentICO, width, height, nil
}

func isSVGElement(name xml.Name, forbidden string) bool {
	return strings.EqualFold(name.Local, forbidden)
}

func inspectSVG(content []byte) (string, int, int, error) {
	decoder := xml.NewDecoder(bytes.NewReader(content))

	decoder.Strict = true

	var (
		root        xml.Name
		attributes  []xml.Attr
		styleDepth  int
		styleText   strings.Builder
		seenRoot    bool
		seenDirect  bool
		seenPI      bool
		seenContent bool
	)

	for {
		token, err := decoder.Token()

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return "", 0, 0, refuseImage("The image must be a PNG, WebP, SVG, or ICO file.")
		}

		switch value := token.(type) {
		case xml.ProcInst:
			if seenRoot || strings.ToLower(value.Target) != "xml" {
				return "", 0, 0, refuseImage("The SVG image must not contain external references.")
			}

			if seenPI || seenContent {
				return "", 0, 0, refuseImage("The SVG image must not contain external references.")
			}

			seenPI = true
		case xml.Directive:
			seenDirect = true
		case xml.StartElement:
			if !seenRoot {
				if value.Name.Local != "svg" ||
					(value.Name.Space != "" && value.Name.Space != "http://www.w3.org/2000/svg") {
					return "", 0, 0, refuseImage("The image must be a PNG, WebP, SVG, or ICO file.")
				}

				root = value.Name
				attributes = value.Attr
				seenRoot = true
			} else if styleDepth > 0 {
				return "", 0, 0, refuseImage("The SVG image must not contain scripts or active content.")
			}

			seenContent = true

			if seenDirect {
				return "", 0, 0, refuseImage("The SVG image must not contain document type declarations.")
			}

			if err := inspectSVGElement(value, styleDepth); err != nil {
				return "", 0, 0, err
			}

			if isSVGElement(value.Name, "style") {
				styleDepth++
			}
		case xml.EndElement:
			if isSVGElement(value.Name, "style") && styleDepth > 0 {
				styleDepth--

				if err := validateSVGStyle(styleText.String()); err != nil {
					return "", 0, 0, err
				}

				styleText.Reset()
			}
		case xml.CharData:
			if styleDepth > 0 {
				styleText.Write(value)
			}
		}
	}

	if !seenRoot || root.Local != "svg" {
		return "", 0, 0, refuseImage("The image must be a PNG, WebP, SVG, or ICO file.")
	}

	width, height, err := svgDimensions(attributes)

	if err != nil {
		return "", 0, 0, err
	}

	return contentSVG, width, height, nil
}

func inspectSVGElement(element xml.StartElement, styleDepth int) error {
	lowered := strings.ToLower(element.Name.Local)

	switch lowered {
	case "script":
		return refuseImage("The SVG image must not contain scripts.")
	case "foreignobject":
		return refuseImage("The SVG image must not contain foreignObject elements.")
	case "iframe", "object", "embed", "handler", "listener", "set", "animate", "animatemotion", "animatetransform":
		return refuseImage("The SVG image must not contain active content.")
	case "style":
		if styleDepth > 0 {
			return refuseImage("The SVG image must not nest style elements.")
		}
	}

	for _, attribute := range element.Attr {
		name := attribute.Name.Local
		value := strings.TrimSpace(attribute.Value)
		loweredName := strings.ToLower(name)

		if attribute.Name.Space == "xmlns" || loweredName == "xmlns" {
			continue
		}

		if strings.HasPrefix(loweredName, "on") && len(loweredName) > 2 {
			return refuseImage("The SVG image must not contain event handlers.")
		}

		if strings.Contains(strings.ToLower(value), "javascript:") {
			return refuseImage("The SVG image must not contain scripts.")
		}

		if loweredName == "href" || loweredName == "src" || loweredName == "base" {
			if loweredName == "base" || !strings.HasPrefix(value, "#") {
				return refuseImage("The SVG image must not contain external references.")
			}
		}

		if loweredName == "style" {
			if err := validateSVGStyle(value); err != nil {
				return err
			}
		} else if err := validateSVGReference(value); err != nil {
			return err
		}
	}

	return nil
}

func validateSVGReference(value string) error {
	lowered := strings.ToLower(value)

	for rest := lowered; ; {
		_, after, found := strings.Cut(rest, "url(")

		if !found {
			return nil
		}

		target := strings.TrimLeftFunc(after, func(symbol rune) bool {
			return symbol < 0x21 || symbol == '\'' || symbol == '"'
		})

		if !strings.HasPrefix(target, "#") {
			return refuseImage("The SVG image must not contain external references.")
		}

		rest = after
	}
}

func validateSVGStyle(style string) error {
	lowered := strings.ToLower(style)

	if strings.Contains(lowered, "@import") {
		return refuseImage("The SVG image must not import external style sheets.")
	}

	if strings.Contains(lowered, "javascript:") {
		return refuseImage("The SVG image must not contain scripts.")
	}

	if strings.Contains(lowered, "expression(") {
		return refuseImage("The SVG image must not contain active content.")
	}

	return validateSVGReference(style)
}

func svgDimensions(attributes []xml.Attr) (int, int, error) {
	viewWidth, viewHeight := 0, 0
	hasView := false
	widthText, heightText := "", ""
	hasWidth, hasHeight := false, false

	for _, attribute := range attributes {
		switch strings.ToLower(attribute.Name.Local) {
		case "viewbox":
			parsed, err := parseViewBox(attribute.Value)

			if err != nil {
				return 0, 0, err
			}

			viewWidth, viewHeight, hasView = parsed[0], parsed[1], true
		case "width":
			widthText, hasWidth = attribute.Value, true
		case "height":
			heightText, hasHeight = attribute.Value, true
		}
	}

	width, height := 0, 0

	if hasView {
		width, height = viewWidth, viewHeight
	}

	if hasWidth {
		number, percent, err := svgLength(widthText)

		if err != nil {
			return 0, 0, err
		}

		if !percent {
			width = number
		} else if !hasView {
			return 0, 0, refuseImage("The SVG image must state a width and height or a viewBox.")
		}
	}

	if hasHeight {
		number, percent, err := svgLength(heightText)

		if err != nil {
			return 0, 0, err
		}

		if !percent {
			height = number
		} else if !hasView {
			return 0, 0, refuseImage("The SVG image must state a width and height or a viewBox.")
		}
	}

	if (!hasWidth || !hasHeight) && !hasView {
		return 0, 0, refuseImage("The SVG image must state a width and height or a viewBox.")
	}

	if width < 1 || height < 1 || width > maxImageSide || height > maxImageSide {
		return 0, 0, refuseImage("The SVG image must be between 1 and 2048 pixels on each side.")
	}

	return width, height, nil
}

func parseViewBox(value string) ([2]int, error) {
	fields := strings.FieldsFunc(value, func(symbol rune) bool {
		return symbol == ',' || symbol == ' ' || symbol == '\t' || symbol == '\r' || symbol == '\n'
	})

	if len(fields) != 4 {
		return [2]int{}, refuseImage("The SVG viewBox must name four numbers.")
	}

	parsed := make([]float64, 4)

	for index, field := range fields {
		number, err := strconv.ParseFloat(field, 64)

		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return [2]int{}, refuseImage("The SVG viewBox must name four numbers.")
		}

		parsed[index] = number
	}

	if parsed[2] <= 0 || parsed[3] <= 0 || parsed[2] > maxImageSide || parsed[3] > maxImageSide {
		return [2]int{}, refuseImage("The SVG image must be between 1 and 2048 pixels on each side.")
	}

	return [2]int{int(math.Round(parsed[2])), int(math.Round(parsed[3]))}, nil
}

func svgLength(value string) (int, bool, error) {
	trimmed := strings.ToLower(strings.TrimSpace(value))

	if strings.HasSuffix(trimmed, "%") {
		number, err := strconv.ParseFloat(strings.TrimSuffix(trimmed, "%"), 64)

		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
			return 0, false, refuseImage("The SVG image has an invalid width or height.")
		}

		return 0, true, nil
	}

	trimmed = strings.TrimSuffix(trimmed, "px")

	number, err := strconv.ParseFloat(trimmed, 64)

	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number <= 0 {
		return 0, false, refuseImage("The SVG image has an invalid width or height.")
	}

	rounded := int(math.Round(number))

	if rounded < 1 || rounded > maxImageSide {
		return 0, false, refuseImage("The SVG image must be between 1 and 2048 pixels on each side.")
	}

	return rounded, false, nil
}
