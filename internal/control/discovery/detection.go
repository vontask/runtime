package discovery

import (
	"context"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/sensitive"
)

// detect returns the detector for the files of one instance.
//
// This function stands in for the detection policies of the control plane. Until they replace it, only the built-in
// detection applies, and a file for which an agent followed an exception is withheld.
func (handler *Handler) detect(context.Context, database.Source, place) (*sensitive.Detector, error) {
	return sensitive.NewDetector(nil), nil
}

func describeFindings(findings []protocol.Finding) []generated.SensitiveFinding {
	described := make([]generated.SensitiveFinding, len(findings))

	for index, found := range findings {
		described[index] = generated.SensitiveFinding{
			Kind:       generated.SensitiveFindingKind(found.Kind),
			Confidence: generated.SensitiveFindingConfidence(found.Confidence),
			Reference:  pointer(found.Reference),
		}

		if len(found.Key) > 0 {
			described[index].Key = &found.Key
		}

		if found.Line > 0 {
			described[index].Line = &found.Line
		}
	}

	return described
}
