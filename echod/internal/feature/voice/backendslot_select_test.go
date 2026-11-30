package voice

import (
	"path/filepath"
	"slices"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// slotBackendSelectVoice is a Voice with the selects built, the wake word ones only: a device's own
// assistant row is not this file's.
func slotBackendSelectVoice(t *testing.T) (*Voice, []*esphome.Select) {
	t.Helper()
	v := wakeCallVoice()
	return v, v.backendSlotSelects()
}

func TestSlotBackendOptionsAreFollowTheDeviceAndTheTwo(t *testing.T) {
	want := []string{backendSlotFollow, config.BackendHomeAssistant.Label(), config.BackendXiaozhi.Label()}
	if got := backendSlotOptions(); !slices.Equal(got, want) {
		t.Fatalf("options %v, want %v", got, want)
	}
	if backendSlotOption("") != backendSlotFollow {
		t.Error("a slot that names no backend is not shown as following the device")
	}
	if backendSlotOption(config.BackendXiaozhi) != config.BackendXiaozhi.Label() {
		t.Error("a slot on xiaozhi is not shown as xiaozhi")
	}
}

// One select per wake word, on that word's assistant sub-device, showing the device's own assistant
// until somebody chooses otherwise.
func TestSlotBackendSelectsSitOnTheirAssistants(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(1).ID("other_word"); err != nil {
		t.Fatal(err)
	}
	_, sels := slotBackendSelectVoice(t)
	if len(sels) != 2 {
		t.Fatalf("%d selects, want one for each wake word", len(sels))
	}
	for n, sel := range sels {
		if sel.DeviceID != component.AssistantDevice(n) || sel.Category != esphome.CategoryConfig {
			t.Fatalf("slot %d select is not a setting of its assistant", n+1)
		}
		if sel.Get() != backendSlotFollow {
			t.Errorf("slot %d shows %q, want %q", n+1, sel.Get(), backendSlotFollow)
		}
		if !slices.Equal(sel.Options, backendSlotOptions()) {
			t.Errorf("slot %d offers %v", n+1, sel.Options)
		}
	}
}

// A choice here is a choice in the config, and the other way round: the two doors are the select and the
// setup page, and the row has to tell the truth about what is saved.
func TestSlotBackendSelectChoosesAsTheConfigDoes(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	for _, n := range []int{0, 1} {
		if err := config.Set().Wake(n).ID([]string{"test_word", "other_word"}[n]); err != nil {
			t.Fatal(err)
		}
	}
	v, sels := slotBackendSelectVoice(t)

	sels[1].OnCommand(config.BackendXiaozhi.Label())
	if got := config.Get().Wake.Slot(1).Backend; got != config.BackendXiaozhi {
		t.Fatalf("the second slot saved %q, want xiaozhi", got)
	}
	if !OnXiaozhi(1) || OnXiaozhi(0) {
		t.Fatal("the select moved the wrong slot")
	}
	if sels[1].Get() != config.BackendXiaozhi.Label() {
		t.Errorf("the select shows %q after choosing xiaozhi", sels[1].Get())
	}

	// The first slot's own row is unchanged by it: the two are separate words.
	if sels[0].Get() != backendSlotFollow {
		t.Errorf("the first slot's row moved with the second's choice: %q", sels[0].Get())
	}

	sels[1].OnCommand(backendSlotFollow)
	if got := config.Get().Wake.Slot(1).Backend; got != "" {
		t.Fatalf("following the device left %q behind", got)
	}
	if sels[1].Get() != backendSlotFollow {
		t.Errorf("the select shows %q after following the device", sels[1].Get())
	}

	// A choice made on the setup page is shown.
	if err := config.Set().Wake(0).Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	v.showSlotBackends()
	if sels[0].Get() != config.BackendHomeAssistant.Label() {
		t.Errorf("the select shows %q, want the saved Home Assistant", sels[0].Get())
	}
}

// A slot set for realtime voice is refused, as it is on the setup page, and the row goes back to what is
// saved rather than showing a choice that was not made.
func TestSlotBackendSelectRefusesASlotOnRealtime(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(1).ID("other_word"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).Realtime(true); err != nil {
		t.Fatal(err)
	}
	_, sels := slotBackendSelectVoice(t)

	sels[1].OnCommand(config.BackendXiaozhi.Label())
	if got := config.Get().Wake.Slot(1).Backend; got != "" {
		t.Fatalf("a slot on realtime voice took %q", got)
	}
	if sels[1].Get() != backendSlotFollow {
		t.Errorf("the row shows %q after a refused choice", sels[1].Get())
	}
}
