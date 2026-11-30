package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type modelServiceObservationRepoStub struct {
	AccountRepository
	ids     []int64
	records []ModelServiceCallRecord
	err     error
}

func (s *modelServiceObservationRepoStub) ListModelServiceCallObservations(_ context.Context, ids []int64) ([]ModelServiceCallRecord, error) {
	s.ids = ids
	return s.records, s.err
}

func TestModelServiceObservationsAttachLatestCallWithoutInventingEvidence(t *testing.T) {
	repo := &modelServiceObservationRepoStub{records: []ModelServiceCallRecord{
		{AccountID: 1, ModelID: "embed", ModelServiceCallObservation: ModelServiceCallObservation{Status: "success", At: "2026-11-28T00:00:00Z", Endpoint: "/v1/embeddings", Historical: true}},
		{AccountID: 1, ModelID: "embed", ModelServiceCallObservation: ModelServiceCallObservation{Status: "failure", At: "2026-11-28T01:00:00Z", Endpoint: "/v1/embeddings", Historical: true}},
		{AccountID: 2, ModelID: "embed", ModelServiceCallObservation: ModelServiceCallObservation{Status: "success", At: "2026-11-28T02:00:00Z", Endpoint: "/v1/embeddings", Historical: true}},
	}}
	svc := &AccountTestService{accountRepo: repo}
	rows := []ModelServiceRow{{AccountID: 1, ModelID: "embed"}, {AccountID: 1, ModelID: "untested"}, {AccountID: 2, ModelID: "embed"}}
	require.NoError(t, svc.AttachModelServiceCallObservations(context.Background(), rows))
	require.Equal(t, []int64{1, 2}, repo.ids)
	require.Equal(t, "failure", rows[0].LastCall.Status)
	require.True(t, rows[0].LastCall.Historical)
	require.Nil(t, rows[1].LastCall)
	require.Equal(t, "success", rows[2].LastCall.Status)
}

func TestModelServiceObservationsMissingRepositoryAndErrorsRemainUnverified(t *testing.T) {
	rows := []ModelServiceRow{{AccountID: 1, ModelID: "embed"}}
	require.NoError(t, (*AccountTestService)(nil).AttachModelServiceCallObservations(context.Background(), rows))
	require.Nil(t, rows[0].LastCall)
	svc := &AccountTestService{accountRepo: &modelServiceObservationRepoStub{err: errors.New("db unavailable")}}
	require.Error(t, svc.AttachModelServiceCallObservations(context.Background(), rows))
	require.Nil(t, rows[0].LastCall)
}

func TestModelServiceObservationsKeepsNativeOperationsSeparatedByEndpoint(t *testing.T) {
	repo := &modelServiceObservationRepoStub{records: []ModelServiceCallRecord{
		{AccountID: 1, ModelID: "voice-backend", ModelServiceCallObservation: ModelServiceCallObservation{Status: "success", At: "2026-11-28T00:00:00Z", Endpoint: "/v1/tts"}},
		{AccountID: 1, ModelID: "transcription-backend", ModelServiceCallObservation: ModelServiceCallObservation{Status: "failure", At: "2026-11-28T01:00:00Z", Endpoint: "/v1/stt"}},
	}}
	svc := &AccountTestService{accountRepo: repo}
	rows := []ModelServiceRow{
		{AccountID: 1, ServiceKinds: []string{"tts"}, SupportedEndpoints: []string{"/v1/tts"}},
		{AccountID: 1, ServiceKinds: []string{"stt"}, SupportedEndpoints: []string{"/v1/stt"}},
		{AccountID: 1, ServiceKinds: []string{"search"}, SupportedEndpoints: []string{"/v1/web_search"}},
	}
	require.NoError(t, svc.AttachModelServiceCallObservations(context.Background(), rows))
	require.NotNil(t, rows[0].LastCall)
	require.Equal(t, "success", rows[0].LastCall.Status)
	require.Equal(t, "/v1/tts", rows[0].LastCall.Endpoint)
	require.Equal(t, "failure", rows[1].LastCall.Status)
	require.Nil(t, rows[2].LastCall, "one native operation must not borrow another operation's call")
}

func TestModelServiceObservationsPurposeFilterCannotBorrowAnotherEndpointSuccess(t *testing.T) {
	repo := &modelServiceObservationRepoStub{records: []ModelServiceCallRecord{
		{AccountID: 1, ModelID: "mixed", ModelServiceCallObservation: ModelServiceCallObservation{Status: "failure", At: "2026-11-28T00:00:00Z", Endpoint: "/v1/audio/speech"}},
		{AccountID: 1, ModelID: "mixed", ModelServiceCallObservation: ModelServiceCallObservation{Status: "success", At: "2026-11-28T01:00:00Z", Endpoint: "/v1/embeddings"}},
	}}
	svc := &AccountTestService{accountRepo: repo}
	ttsRows := []ModelServiceRow{{AccountID: 1, ModelID: "mixed"}}
	require.NoError(t, svc.AttachModelServiceCallObservations(context.Background(), ttsRows, "tts"))
	require.NotNil(t, ttsRows[0].LastCall)
	require.Equal(t, "/v1/audio/speech", ttsRows[0].LastCall.Endpoint)
	require.Equal(t, "failure", ttsRows[0].LastCall.Status)
	require.True(t, ttsRows[0].LastCall.Historical)
	unverifiedRows := []ModelServiceRow{{AccountID: 1, ModelID: "mixed"}}
	require.NoError(t, svc.AttachModelServiceCallObservations(context.Background(), unverifiedRows, "rerank"))
	require.Nil(t, unverifiedRows[0].LastCall)
	overviewRows := []ModelServiceRow{{AccountID: 1, ModelID: "mixed"}}
	require.NoError(t, svc.AttachModelServiceCallObservations(context.Background(), overviewRows))
	require.Equal(t, "/v1/embeddings", overviewRows[0].LastCall.Endpoint)
	require.Equal(t, "success", overviewRows[0].LastCall.Status)
}
