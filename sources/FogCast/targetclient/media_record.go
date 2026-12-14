package targetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

var errMediaRecordRequest = &protocol.APIError{Code: protocol.CodeBadRequest, Message: "saved media request is invalid", Phase: "request"}

// InspectMediaRecord reports what the kit has saved for one library disk.
// It changes nothing, so it needs no kit lease.
func (c *Client) InspectMediaRecord(ctx context.Context, id protocol.MediaRecordIdentity) (protocol.MediaRecord, error) {
	if !id.Valid() {
		return protocol.MediaRecord{}, errMediaRecordRequest
	}
	return c.mediaRecord(ctx, "/v1/library/media/record", id)
}

// InspectMediaRecords reports what the kit has saved for each identity, in
// the order asked. It changes nothing, so it needs no kit lease.
func (c *Client) InspectMediaRecords(ctx context.Context, ids []protocol.MediaRecordIdentity) ([]protocol.MediaRecord, error) {
	if len(ids) == 0 || len(ids) > protocol.MaxMediaRecordBatch {
		return nil, errMediaRecordRequest
	}
	for _, id := range ids {
		if !id.Valid() {
			return nil, errMediaRecordRequest
		}
	}
	body, err := json.Marshal(struct {
		Records []protocol.MediaRecordIdentity `json:"records"`
	}{ids})
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/library/media/records", nil).String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	response, err := c.httpClient.Do(r)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		return nil, newTransferError(err)
	}
	defer response.Body.Close()
	var result struct {
		Records []protocol.MediaRecord `json:"records"`
	}
	if err = decodeResponse(response, &result); err != nil {
		return nil, err
	}
	invalid := len(result.Records) != len(ids)
	for i := 0; !invalid && i < len(result.Records); i++ {
		invalid = !result.Records[i].Valid()
	}
	if invalid {
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "saved media response is invalid", Phase: "recovery"}
	}
	return result.Records, nil
}

// DiscardMediaRecord removes one library disk's saved record. The record
// must still have d.ExpectedRevision. Like a settings change it takes the
// kit lease for the request when this client does not already hold it, and
// gives it back after a successful response or a definite non-BUSY refusal.
func (c *Client) DiscardMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) (protocol.MediaRecord, error) {
	if !d.Valid() {
		return protocol.MediaRecord{}, errMediaRecordRequest
	}
	hadLease := c.kitLease.CurrentToken() != ""
	record, err := c.mediaRecord(ctx, "/v1/library/media/record/discard", d)
	if err == nil && record.State != protocol.MediaRecordAbsent {
		err = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "saved media was not discarded", Phase: "recovery"}
	}
	// A busy kit refuses before it removes anything, but another concurrent
	// discard may still be using the shared grant borrowed for this request.
	if err = c.finishSettingsLease(ctx, !hadLease, err); err != nil {
		return protocol.MediaRecord{}, err
	}
	return record, nil
}

func (c *Client) mediaRecord(ctx context.Context, path string, payload any) (protocol.MediaRecord, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return protocol.MediaRecord{}, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(path, nil).String(), bytes.NewReader(body))
	if err != nil {
		return protocol.MediaRecord{}, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	if err = c.authorizeMutation(r); err != nil {
		return protocol.MediaRecord{}, err
	}
	response, err := c.httpClient.Do(r)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		return protocol.MediaRecord{}, newTransferError(err)
	}
	defer response.Body.Close()
	var record protocol.MediaRecord
	if err = decodeResponse(response, &record); err != nil {
		return protocol.MediaRecord{}, err
	}
	if !record.Valid() {
		return protocol.MediaRecord{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "saved media response is invalid", Phase: "recovery"}
	}
	return record, nil
}

// ExportMediaRecord fetches the image held in one library disk's saved
// record, when it still has d.ExpectedRevision. Nothing on the kit changes.
func (c *Client) ExportMediaRecord(ctx context.Context, d protocol.MediaRecordDiscard) ([]byte, error) {
	if !d.Valid() {
		return nil, errMediaRecordRequest
	}
	body, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("/v1/library/media/record/export", nil).String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+c.token)
	r.Header.Set("Content-Type", "application/json")
	response, err := c.httpClient.Do(r)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		return nil, newTransferError(err)
	}
	defer response.Body.Close()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, newTransferError(err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, decodeResponse(&http.Response{StatusCode: response.StatusCode, Body: io.NopCloser(bytes.NewReader(data)), Header: response.Header}, &struct{}{})
	}
	if !protocol.AdmitLibraryFloppySize(int64(len(data))) && !protocol.AdmitPcFloppySize(int64(len(data))) {
		return nil, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "saved media image is the wrong size", Phase: "recovery"}
	}
	return data, nil
}
