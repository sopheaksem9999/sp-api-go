package envelope_test

import (
	"testing"

	"github.com/sopheaksem9999/sp-api-go/envelope"
)

func TestErrorCodeValuesMatchPHP(t *testing.T) {
	if envelope.Success != 0 || envelope.GeneralError != 10000 || envelope.InvalidAccess != 10002 ||
		envelope.InvalidRequest != 10004 || envelope.ResourceNotFound != 10009 ||
		envelope.InternalError != 10010 || envelope.VersionConflict != 10016 {
		t.Fatalf("error codes drifted from PHP taxonomy")
	}
}

func TestVersionConflictCarriesCurrentRecord(t *testing.T) {
	e := envelope.NewVersionConflict(map[string]any{"id": 1})
	if e.Status != 409 || e.Code != envelope.VersionConflict || e.Errors["current_record"] == nil {
		t.Fatalf("unexpected conflict error: %+v", e)
	}
}
