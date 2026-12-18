//go:build windows && amd64

package wincloud

import "testing"

func TestAutomaticNativeJournal(t *testing.T) {
	result, err := Check()
	if err != nil {
		t.Fatal(err)
	}
	if result.Fetches < 1 || result.StagedBytes != 27 || result.RestoredBytes != 27 {
		t.Fatalf("invalid native result: %+v", result)
	}
	t.Logf("native hydration=%s local save=%s automatic stage=%s", result.Hydration, result.LocalSave, result.StageDelay)
}
