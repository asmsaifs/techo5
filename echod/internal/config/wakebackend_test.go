package config

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// Which assistant a wake word reaches is chosen on the device that hears it, like realtime voice and a
// call on a wake word: a settings file from another house names assistants this device may not have set
// up, so a restore keeps this device's own choice and drops the file's.
func TestASlotsBackendNeverTravelsWithASettingsFile(t *testing.T) {
	here := Defaults()
	here.Wake.Words = []WakeWord{DefaultWakeWord()}
	here.Wake.Words[0].Backend = BackendHomeAssistant

	from := Defaults()
	from.Wake.Words = []WakeWord{DefaultWakeWord()}
	from.Wake.Words[0].Backend = BackendXiaozhi

	b, err := Export(from, "", "v0")
	if err != nil {
		t.Fatal(err)
	}
	var file File
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	var exported Config
	if err := json.Unmarshal(file.Settings, &exported); err != nil {
		t.Fatal(err)
	}
	if got := exported.Wake.Slot(0).Backend; got != "" {
		t.Fatal("a slot's backend was exported: " + string(got))
	}

	// A hand-written file does not choose it either.
	file.Settings, _ = json.Marshal(from)
	b, _ = json.Marshal(file)

	got, err := Restored(here, b, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Wake.Words[0].Backend != BackendHomeAssistant {
		t.Fatalf("this device's own choice was taken over by the file: %q", got.Config.Wake.Words[0].Backend)
	}

	empty := Defaults()
	got, err = Restored(empty, b, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Config.Wake.Words[0].Backend != "" {
		t.Fatalf("a file pointed a slot at %q", got.Config.Wake.Words[0].Backend)
	}
}

func TestASlotHasOneAssistantToReach(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Wake(0).ID("test_word"); err != nil {
		t.Fatal(err)
	}
	if err := st.Set().Wake(0).Backend(BackendXiaozhi); err != nil {
		t.Fatalf("choosing xiaozhi: %v", err)
	}
	if err := st.Set().Wake(0).Realtime(true); err == nil {
		t.Fatal("a slot on xiaozhi took realtime voice")
	}
	if err := st.Set().Wake(0).CallContact("Chat service"); err == nil {
		t.Fatal("a slot on xiaozhi took a contact to call")
	}
	if got := st.Get().Wake.Slot(0).Backend; got != BackendXiaozhi {
		t.Fatalf("a refused choice moved the slot to %q", got)
	}
	if err := st.Set().Wake(0).Backend(""); err != nil {
		t.Fatal(err)
	}
	if got := st.Get().Wake.Slot(0).Backend; got != "" {
		t.Fatalf("clearing left %q behind", got)
	}
}
