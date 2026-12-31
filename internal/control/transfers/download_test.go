package transfers

import (
	"errors"
	"slices"
	"testing"

	"github.com/vontask/runtime/internal/control/fault"
	"github.com/vontask/runtime/internal/protocol"
)

func TestRangesAreRead(t *testing.T) {
	known, part := int64(1000), int64(100)
	whole := &Transfer{Size: &known, PartSize: &part}
	growing := &Transfer{PartSize: &part, Source: End{Details: Details{Archive: true}}}
	growing.spans = []protocol.TransferSpan{{Size: 550}}

	for _, test := range []struct {
		transfer *Transfer
		header   string
		want     span
		code     string
	}{
		{transfer: whole, header: "", want: span{end: 1000}},
		{transfer: whole, header: "bytes=0-0", want: span{end: 1, partial: true}},
		{transfer: whole, header: "bytes=10-", want: span{start: 10, end: 1000, partial: true}},
		{transfer: whole, header: "bytes=10-5000", want: span{start: 10, end: 1000, partial: true}},
		{transfer: whole, header: "bytes=0-9223372036854775807", want: span{end: 1000, partial: true}},
		{transfer: whole, header: "bytes=-5", want: span{start: 995, end: 1000, partial: true}},
		{transfer: whole, header: "bytes=-5000", want: span{end: 1000, partial: true}},
		{transfer: whole, header: "bytes=-0", code: "range_invalid"},
		{transfer: whole, header: "bytes=1000-", code: "range_invalid"},
		{transfer: whole, header: "bytes=5-3", want: span{end: 1000}},
		{transfer: whole, header: "bytes=1-2,4-5", want: span{end: 1000}},
		{transfer: whole, header: "lines=1-2", want: span{end: 1000}},
		{transfer: whole, header: "bytes=x-", want: span{end: 1000}},
		{transfer: whole, header: "bytes=9223372036854775807-9223372036854775807", code: "range_invalid"},
		{transfer: growing, header: "bytes=300-399", want: span{start: 300, end: 400, partial: true}},
		{transfer: growing, header: "bytes=600-", code: "transfer_growing"},
		{transfer: growing, header: "bytes=200-299", code: "transfer_passed"},
		{transfer: growing, header: "", code: "transfer_passed"},
	} {
		found, err := test.transfer.interpret(test.header)
		code := ""

		var failure *fault.Error

		if errors.As(err, &failure) {
			code = failure.Code
		}

		if code != test.code || (err == nil && found != test.want) {
			t.Errorf("%q: %+v, %v", test.header, found, err)
		}
	}
}

func TestReceivedRunsAreMerged(t *testing.T) {
	runs := []protocol.TransferSpan{{Offset: 10, Size: 10}, {Offset: 40, Size: 10}}

	for added, want := range map[protocol.TransferSpan][]protocol.TransferSpan{
		{Offset: 0, Size: 5}:   {{Offset: 0, Size: 5}, {Offset: 10, Size: 10}, {Offset: 40, Size: 10}},
		{Offset: 0, Size: 10}:  {{Offset: 0, Size: 20}, {Offset: 40, Size: 10}},
		{Offset: 25, Size: 5}:  {{Offset: 10, Size: 10}, {Offset: 25, Size: 5}, {Offset: 40, Size: 10}},
		{Offset: 15, Size: 30}: {{Offset: 10, Size: 40}},
		{Offset: 12, Size: 3}:  {{Offset: 10, Size: 10}, {Offset: 40, Size: 10}},
		{Offset: 50, Size: 1}:  {{Offset: 10, Size: 10}, {Offset: 40, Size: 11}},
		{Offset: 60, Size: 1}:  {{Offset: 10, Size: 10}, {Offset: 40, Size: 10}, {Offset: 60, Size: 1}},
	} {
		if found := merge(runs, added); !slices.Equal(found, want) {
			t.Errorf("%+v: %+v", added, found)
		}
	}
}
