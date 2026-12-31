package delivery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/vontask/runtime/internal/control/httpapi/generated"
)

// ecsVersion is the version of the Elastic Common Schema that the documents conform to.
const ecsVersion = "9.6.0"

const sourceName = "vontask-runtime"

// message is one batch as an endpoint of a format receives it.
type message struct {
	media string

	// scheme precedes the credential in the authorisation header.
	scheme string

	body []byte

	// acknowledged checks the answer to an accepted request, or is nil when its status says enough.
	acknowledged func(answer []byte) bool
}

// feedLine is what the other formats take from a line of the feed.
type feedLine struct {
	Type string `json:"type"`

	Chain string `json:"chain"`

	Sequence int64 `json:"sequence"`

	Hash string `json:"hash"`

	Record *struct {
		ID string `json:"id"`

		At time.Time `json:"at"`

		Action string `json:"action"`

		Outcome string `json:"outcome"`

		Code string `json:"code"`

		RequestID string `json:"requestId"`

		WorkspaceID string `json:"workspaceId"`

		Actor struct {
			ID string `json:"id"`

			Name string `json:"name"`

			Kind string `json:"kind"`
		} `json:"actor"`
	} `json:"record"`
}

// compose puts newline-delimited lines of the feed into a format. Every format keeps the chain and sequence of each line,
// by which a receiver removes repeats and finds gaps. The time stands for lines that have none of their own.
func compose(format generated.DestinationFormat, content []byte, now time.Time) (message, error) {
	switch format {
	case generated.SplunkHec:
		body, err := convert(content, envelop)

		return message{media: "application/json", scheme: "Splunk", body: body, acknowledged: collected}, err
	case generated.Ecs:
		body, err := convert(content, func(text []byte, line feedLine) any {
			return document(text, line, now)
		})

		return message{media: "application/x-ndjson", scheme: "Bearer", body: body}, err
	default:
		return message{media: "application/x-ndjson", scheme: "Bearer", body: content}, nil
	}
}

func convert(content []byte, shape func(text []byte, line feedLine) any) ([]byte, error) {
	var body bytes.Buffer

	encoder := json.NewEncoder(&body)

	encoder.SetEscapeHTML(false)

	for text := range bytes.Lines(content) {
		var line feedLine

		text = bytes.TrimSuffix(text, []byte{'\n'})

		if err := json.Unmarshal(text, &line); err != nil {
			return nil, fmt.Errorf("decode audit line: %w", err)
		}

		if err := encoder.Encode(shape(text, line)); err != nil {
			return nil, fmt.Errorf("encode audit line: %w", err)
		}
	}

	return body.Bytes(), nil
}

// envelop wraps a line for the event endpoint of a Splunk HTTP Event Collector.
func envelop(text []byte, line feedLine) any {
	event := map[string]any{
		"source":     sourceName,
		"sourcetype": "vontask:runtime:audit",
		"event":      json.RawMessage(text),
		"fields":     map[string]string{"chain": line.Chain, "sequence": strconv.FormatInt(line.Sequence, 10)},
	}

	// Splunk stamps a line without a time of its own when it arrives.
	if line.Record != nil {
		event["time"] = json.Number(fmt.Sprintf("%d.%06d", line.Record.At.Unix(), line.Record.At.Nanosecond()/1000))
	}

	return event
}

// collected reports the collector's own status for success. Its text is ignored.
func collected(answer []byte) bool {
	var reply struct {
		Code *int `json:"code"`
	}

	return json.Unmarshal(answer, &reply) == nil && reply.Code != nil && *reply.Code == 0
}

// document describes a line in the Elastic Common Schema. The line itself stays in event.original, so nothing is lost.
func document(text []byte, line feedLine, now time.Time) any {
	event := map[string]any{
		"kind":     "event",
		"module":   sourceName,
		"dataset":  sourceName + ".audit",
		"sequence": line.Sequence,
		"original": string(text),
		"action":   "audit." + line.Type,
	}

	trail := map[string]any{"chain": line.Chain, "type": line.Type}
	root := map[string]any{
		"@timestamp": now.UTC(),
		"ecs":        map[string]string{"version": ecsVersion},
		"observer":   map[string]string{"vendor": "Vontask", "product": "Runtime"},
		"event":      event,
		"vontask":    map[string]any{"audit": trail},
	}

	if line.Hash != "" {
		event["hash"] = line.Hash
	}

	record := line.Record

	if record == nil {
		return root
	}

	root["@timestamp"] = record.At
	event["id"] = record.ID
	event["action"] = record.Action
	event["outcome"] = "unknown"

	switch record.Outcome {
	case "succeeded":
		event["outcome"] = "success"
	case "failed", "denied":
		event["outcome"] = "failure"
	}

	if record.Code != "" {
		event["reason"] = record.Code
	}

	user := map[string]string{}

	if record.Actor.ID != "" {
		user["id"] = record.Actor.ID
	}

	if record.Actor.Name != "" {
		user["name"] = record.Actor.Name
	}

	if len(user) > 0 {
		root["user"] = user
	}

	// Who acted and how it ended, as Runtime names them.
	trail["actorKind"] = record.Actor.Kind
	trail["outcome"] = record.Outcome

	if record.WorkspaceID != "" {
		root["organization"] = map[string]string{"id": record.WorkspaceID}
	}

	if record.RequestID != "" {
		root["http"] = map[string]any{"request": map[string]string{"id": record.RequestID}}
	}

	return root
}
