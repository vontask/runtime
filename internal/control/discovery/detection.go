package discovery

import (
	"context"
	"maps"
	"slices"

	"github.com/google/uuid"

	"github.com/vontask/runtime/internal/control/database"
	"github.com/vontask/runtime/internal/control/governance"
	"github.com/vontask/runtime/internal/control/httpapi/generated"
	"github.com/vontask/runtime/internal/protocol"
	"github.com/vontask/runtime/internal/sensitive"
)

// detect returns the detector for the files of each instance, which follows the detection policies that cover it.
func detect(
	ctx context.Context,
	source database.Source,
	workspace uuid.UUID,
	spots []place,
) (map[uuid.UUID]*sensitive.Detector, error) {
	detectors := make(map[uuid.UUID]*sensitive.Detector, len(spots))
	shared := map[governance.LoopPlace]*sensitive.Detector{}

	if len(spots) == 0 {
		return detectors, nil
	}

	for _, spot := range spots {
		shared[spot.governed()] = nil
	}

	detections, err := governance.ResolveDetection(ctx, source, workspace, slices.Collect(maps.Keys(shared)))

	if err != nil {
		return nil, err
	}

	for target, detection := range detections {
		shared[target] = sensitive.NewDetector(detection.Rules)
	}

	for _, spot := range spots {
		detectors[spot.instance] = shared[spot.governed()]
	}

	return detectors, nil
}

func (spot place) governed() governance.LoopPlace {
	return governance.LoopPlace{Application: spot.application, Environment: spot.environment}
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
