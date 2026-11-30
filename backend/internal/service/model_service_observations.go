package service

import (
	"context"
	"slices"
	"time"
)

// ModelServiceCallObservation is evidence of a historical call, never a claim
// that the account/model is currently healthy or callable.
type ModelServiceCallObservation struct {
	Status     string `json:"status"`
	At         string `json:"at"`
	Endpoint   string `json:"endpoint"`
	Message    string `json:"message,omitempty"`
	Historical bool   `json:"historical"`
}

type ModelServiceCallRecord struct {
	AccountID int64
	ModelID   string
	ModelServiceCallObservation
}

// ModelServiceCallObservationReader is optional so repositories without stored
// call telemetry can continue serving catalog snapshots.
type ModelServiceCallObservationReader interface {
	ListModelServiceCallObservations(context.Context, []int64) ([]ModelServiceCallRecord, error)
}

func (s *AccountTestService) AttachModelServiceCallObservations(ctx context.Context, rows []ModelServiceRow, serviceKinds ...string) error {
	if s == nil || len(rows) == 0 {
		return nil
	}
	reader, ok := s.accountRepo.(ModelServiceCallObservationReader)
	if !ok {
		return nil
	}
	kind := ""
	if len(serviceKinds) > 0 {
		kind = serviceKinds[0]
	}
	ids := make([]int64, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	for _, row := range rows {
		if row.AccountID > 0 && !seen[row.AccountID] {
			seen[row.AccountID] = true
			ids = append(ids, row.AccountID)
		}
	}
	records, err := reader.ListModelServiceCallObservations(ctx, ids)
	if err != nil {
		return err
	}
	type key struct {
		accountID int64
		modelID   string
	}
	candidates := make(map[key][]ModelServiceCallObservation)
	for _, record := range records {
		if kind != "" && endpointModelServiceKind(record.Endpoint) != kind {
			continue
		}
		_, err := time.Parse(time.RFC3339Nano, record.At)
		if err != nil || (record.Status != "success" && record.Status != "failure") || record.Endpoint == "" {
			continue
		}
		k := key{record.AccountID, record.ModelID}
		observation := record.ModelServiceCallObservation
		observation.Historical = true
		candidates[k] = append(candidates[k], observation)
		if record.ModelID != "" {
			// Native rows deliberately omit a model, while telemetry can retain
			// the provider's internal model. Match those rows by endpoint below.
			nativeKey := key{record.AccountID, ""}
			candidates[nativeKey] = append(candidates[nativeKey], observation)
		}
	}
	for i := range rows {
		var latestAt time.Time
		for _, observation := range candidates[key{rows[i].AccountID, rows[i].ModelID}] {
			// Native operations share an empty model ID. Their endpoint is the
			// identity that keeps speech, transcription and search evidence apart.
			if rows[i].ModelID == "" && !slices.Contains(rows[i].SupportedEndpoints, observation.Endpoint) &&
				!slices.Contains(rows[i].DeclaredEndpoints, observation.Endpoint) {
				continue
			}
			at, _ := time.Parse(time.RFC3339Nano, observation.At)
			if rows[i].LastCall == nil || at.After(latestAt) ||
				(at.Equal(latestAt) && observation.Status == "failure") {
				rows[i].LastCall = &observation
				latestAt = at
			}
		}
	}
	return nil
}
