package assettest

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/vontask/runtime/internal/asset"
)

// Fake is an S3-compatible server in memory whose faults a test chooses. It does not verify signatures.
type Fake struct {
	// Careless accepts a part whose digest is wrong, as a store without support for digests does.
	Careless bool

	// Forgetful replaces an existing object although the request forbids it.
	Forgetful bool

	// Denied holds the permissions that the key lacks, such as s3:GetObject.
	Denied []string

	mutex sync.Mutex

	objects map[string][]byte

	uploads map[string]*session

	started int
}

type session struct {
	key string

	parts map[int][]byte
}

type listedObject struct {
	Key string

	Size int
}

type listedPart struct {
	PartNumber int

	ETag string

	Size int
}

type listedUpload struct {
	Key string

	UploadID string `xml:"UploadId"`
}

type answer struct {
	XMLName xml.Name

	Contents []listedObject `xml:",omitempty"`

	Part []listedPart `xml:",omitempty"`

	Upload []listedUpload `xml:",omitempty"`

	UploadID string `xml:"UploadId,omitempty"`

	ETag string `xml:",omitempty"`

	Code string `xml:",omitempty"`
}

// Serve starts the server and returns access to its only bucket.
func (fake *Fake) Serve(t testing.TB) asset.Access {
	t.Helper()

	fake.objects = map[string][]byte{}
	fake.uploads = map[string]*session{}

	server := httptest.NewServer(fake)

	t.Cleanup(server.Close)

	return asset.Access{
		Bucket: bucket, Endpoint: server.URL, Region: "us-east-1", Identifier: identifier, Secret: secret, Path: true,
	}
}

// Keys returns the names of all objects and of the keys of unfinished uploads.
func (fake *Fake) Keys() []string {
	fake.mutex.Lock()

	defer fake.mutex.Unlock()

	var keys []string

	for key := range fake.objects {
		keys = append(keys, key)
	}

	for _, upload := range fake.uploads {
		keys = append(keys, upload.key)
	}

	slices.Sort(keys)

	return keys
}

func (fake *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	content, _ := io.ReadAll(r.Body)

	fake.mutex.Lock()

	defer fake.mutex.Unlock()

	found, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	query := r.URL.Query()

	if found != bucket {
		refuse(w, http.StatusNotFound, "NoSuchBucket")

		return
	}

	if slices.Contains(fake.Denied, permission(r, key)) {
		refuse(w, http.StatusForbidden, "AccessDenied")

		return
	}

	switch {
	case key == "" && query.Has("uploads"):
		fake.listUploads(w, query.Get("prefix"))
	case key == "":
		fake.listObjects(w, query.Get("prefix"))
	case r.Method == http.MethodPost && query.Has("uploads"):
		fake.started++

		id := strconv.Itoa(fake.started)

		fake.uploads[id] = &session{key: key, parts: map[int][]byte{}}

		respond(w, http.StatusOK, "InitiateMultipartUploadResult", answer{UploadID: id})
	case query.Has("uploadId"):
		fake.continueUpload(w, r, key, content)
	default:
		fake.serveObject(w, r, key, content)
	}
}

// permission names what a request needs, as the documentation of S3 does.
func permission(r *http.Request, key string) string {
	query := r.URL.Query()

	switch {
	case key == "" && query.Has("uploads"):
		return "s3:ListBucketMultipartUploads"
	case key == "":
		return "s3:ListBucket"
	case r.Method == http.MethodDelete && query.Has("uploadId"):
		return "s3:AbortMultipartUpload"
	case r.Method == http.MethodDelete:
		return "s3:DeleteObject"
	case r.Method == http.MethodGet && query.Has("uploadId"):
		return "s3:ListMultipartUploadParts"
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		return "s3:GetObject"
	default:
		return "s3:PutObject"
	}
}

func (fake *Fake) listObjects(w http.ResponseWriter, prefix string) {
	var listed []listedObject

	for key, content := range fake.objects {
		if strings.HasPrefix(key, prefix) {
			listed = append(listed, listedObject{Key: key, Size: len(content)})
		}
	}

	respond(w, http.StatusOK, "ListBucketResult", answer{Contents: listed})
}

func (fake *Fake) listUploads(w http.ResponseWriter, prefix string) {
	var listed []listedUpload

	for id, upload := range fake.uploads {
		if strings.HasPrefix(upload.key, prefix) {
			listed = append(listed, listedUpload{Key: upload.key, UploadID: id})
		}
	}

	respond(w, http.StatusOK, "ListMultipartUploadsResult", answer{Upload: listed})
}

func (fake *Fake) continueUpload(w http.ResponseWriter, r *http.Request, key string, content []byte) {
	id := r.URL.Query().Get("uploadId")
	upload := fake.uploads[id]

	if upload == nil || upload.key != key {
		refuse(w, http.StatusNotFound, "NoSuchUpload")

		return
	}

	switch r.Method {
	case http.MethodPut:
		sum := sha256.Sum256(content)
		expected := r.Header.Get("X-Amz-Checksum-Sha256")

		if !fake.Careless && expected != "" && expected != base64.StdEncoding.EncodeToString(sum[:]) {
			refuse(w, http.StatusBadRequest, "BadDigest")

			return
		}

		number, _ := strconv.Atoi(r.URL.Query().Get("partNumber"))

		upload.parts[number] = content

		w.Header().Set("ETag", tag(content))
	case http.MethodGet:
		var listed []listedPart

		for number, part := range upload.parts {
			listed = append(listed, listedPart{PartNumber: number, ETag: tag(part), Size: len(part)})
		}

		respond(w, http.StatusOK, "ListPartsResult", answer{Part: listed})
	case http.MethodDelete:
		delete(fake.uploads, id)

		w.WriteHeader(http.StatusNoContent)
	case http.MethodPost:
		if !fake.admit(w, r, key) {
			return
		}

		var whole []byte

		for number := range len(upload.parts) {
			whole = append(whole, upload.parts[number+1]...)
		}

		fake.objects[key] = whole

		delete(fake.uploads, id)

		respond(w, http.StatusOK, "CompleteMultipartUploadResult", answer{ETag: tag(whole)})
	}
}

func (fake *Fake) serveObject(w http.ResponseWriter, r *http.Request, key string, content []byte) {
	found, exists := fake.objects[key]

	switch r.Method {
	case http.MethodPut:
		if fake.admit(w, r, key) {
			fake.objects[key] = content

			w.Header().Set("ETag", tag(content))
		}
	case http.MethodDelete:
		delete(fake.objects, key)

		w.WriteHeader(http.StatusNoContent)
	default:
		// Amazon S3 does not tell a key that cannot list whether an object exists.
		if !exists && slices.Contains(fake.Denied, "s3:ListBucket") {
			refuse(w, http.StatusForbidden, "AccessDenied")

			return
		}

		if !exists {
			refuse(w, http.StatusNotFound, "NoSuchKey")

			return
		}

		start, _ := strconv.Atoi(strings.Trim(strings.TrimPrefix(r.Header.Get("Range"), "bytes="), "-"))

		w.Header().Set("Content-Length", strconv.Itoa(len(found)-start))

		_, _ = w.Write(found[start:])
	}
}

// admit refuses to replace an object when the request asks for that.
func (fake *Fake) admit(w http.ResponseWriter, r *http.Request, key string) bool {
	_, exists := fake.objects[key]

	if exists && !fake.Forgetful && r.Header.Get("If-None-Match") == "*" {
		refuse(w, http.StatusPreconditionFailed, "PreconditionFailed")

		return false
	}

	return true
}

func refuse(w http.ResponseWriter, status int, code string) {
	respond(w, status, "Error", answer{Code: code})
}

func respond(w http.ResponseWriter, status int, name string, body answer) {
	var content bytes.Buffer

	body.XMLName.Local = name

	_ = xml.NewEncoder(&content).Encode(body)

	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)

	_, _ = w.Write(content.Bytes())
}

func tag(content []byte) string {
	sum := sha256.Sum256(content)

	return `"` + hex.EncodeToString(sum[:16]) + `"`
}
