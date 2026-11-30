package voice

// An assistant per wake word slot (config.WakeWord.Backend).
//
// What is checked here is the routing, not the turns: a turn needs a satellite, a microphone and a
// network, so the question these tests ask is which assistant a slot's word would reach, and what the
// parts that report on the device's own assistant — Home Assistant's streaming run, the nearest-device
// arbitration, the screen, the second assistant behind the action button — say about a slot that names
// its own. The one thing that has to hold throughout is that an empty slot is the slot every device had
// before this existed: it follows the switch, and moving the switch still moves it.

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// backendSlotOn is a device with two wake words and its settings on disk, which is what these read.
func backendSlotOn(t *testing.T) {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).ID("test_word"); err != nil {
		t.Fatalf("setting up the first word: %v", err)
	}
	if err := config.Set().Wake(1).ID("other_word"); err != nil {
		t.Fatalf("setting up the second word: %v", err)
	}
}

// Nothing named: every slot is the switch's, including a slot that does not exist, which is what an
// existing configuration looks like after an update.
func TestASlotThatNamesNoBackendFollowsTheSwitch(t *testing.T) {
	backendSlotOn(t)

	if got := BackendAt(0); got != config.DefaultVoiceBackend {
		t.Errorf("a fresh slot is on %q, want the device's own %q", got, config.DefaultVoiceBackend)
	}
	if err := config.Set().Voice().Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []int{0, 1, 2, 9} {
		if !OnXiaozhi(slot) {
			t.Errorf("slot %d did not move with the switch set to xiaozhi", slot+1)
		}
	}
	if err := config.Set().Voice().Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []int{0, 1} {
		if OnXiaozhi(slot) {
			t.Errorf("slot %d stayed on xiaozhi after the switch moved back", slot+1)
		}
	}
	if XiaozhiAnywhere() {
		t.Error("the device says xiaozhi answers somewhere with every slot on Home Assistant")
	}
}

// A slot that names one keeps it, and the other slot is still the switch's — the point of the whole
// setting: one word for each assistant at the same time.
func TestASlotThatNamesABackendKeepsIt(t *testing.T) {
	backendSlotOn(t)

	if err := config.Set().Wake(1).Backend(config.BackendXiaozhi); err != nil {
		t.Fatalf("choosing xiaozhi for the second word: %v", err)
	}
	if got := BackendAt(1); got != config.BackendXiaozhi {
		t.Errorf("the second slot is on %q, want xiaozhi", got)
	}
	if OnXiaozhi(0) {
		t.Error("the first slot moved with the second one's choice")
	}
	if !XiaozhiAnywhere() {
		t.Error("the device does not report xiaozhi as answering, with a slot on it")
	}

	// The switch moving does not move the slot that named its own, and a slot can name the other way
	// round too: Home Assistant kept while the device is on xiaozhi.
	if err := config.Set().Voice().Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	if got := BackendAt(0); got != config.BackendHomeAssistant {
		t.Errorf("the first slot followed the switch to %q, though it names Home Assistant", got)
	}

	// Cleared, it follows the switch again.
	if err := config.Set().Wake(0).Backend(""); err != nil {
		t.Fatal(err)
	}
	if got := BackendAt(0); got != config.BackendXiaozhi {
		t.Errorf("the first slot is on %q after its own choice was cleared, want the switch's xiaozhi", got)
	}
}

// A value this build does not have settles, as the switch's own does: a slot cannot be pointed at an
// assistant that is not here.
func TestASlotSettlesABackendThisBuildDoesNotHave(t *testing.T) {
	backendSlotOn(t)

	if err := config.Set().Wake(0).Backend("somebody else's backend"); err != nil {
		t.Fatalf("a value from a newer build was refused: %v", err)
	}
	if got := config.Get().Wake.Slot(0).Backend; got != config.DefaultVoiceBackend {
		t.Errorf("the slot stores %q, want it settled to %q", got, config.DefaultVoiceBackend)
	}
}

// One assistant per slot: realtime voice, a contact, and a backend of its own all answer the word in
// place of the slot's usual assistant, so a slot has one of them and each refuses the others.
func TestASlotIsOneAssistantAtATime(t *testing.T) {
	backendSlotOn(t)

	if err := config.Set().Wake(0).Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Realtime(true); err == nil {
		t.Error("a slot on xiaozhi took realtime voice as well")
	}
	if err := config.Set().Wake(0).CallContact("Chat service"); err == nil {
		t.Error("a slot on xiaozhi took a contact to call as well")
	}
	if got := config.Get().Wake.Slot(0).Backend; got != config.BackendXiaozhi {
		t.Errorf("a refused choice moved the slot to %q", got)
	}

	// The other way round: realtime voice first, and the backend refused.
	if err := config.Set().Wake(0).Backend(""); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Realtime(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Backend(config.BackendXiaozhi); err == nil {
		t.Error("a slot on realtime voice took a backend of its own")
	}

	// And a slot that calls a contact refuses one too.
	if err := config.Set().Wake(0).Realtime(false); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).CallContact("Chat service"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Backend(config.BackendXiaozhi); err == nil {
		t.Error("a slot that calls a contact took a backend of its own")
	}
}

// Home Assistant is never asked to listen for a word that is xiaozhi's, and is asked about a word that
// named Home Assistant even while the device's switch is on xiaozhi.
func TestOnlyHomeAssistantsSlotsAreSentToIt(t *testing.T) {
	backendSlotOn(t)

	if !haAnswers(0) || !haAnswers(1) {
		t.Fatal("a device on Home Assistant does not send its words to it")
	}
	if err := config.Set().Wake(1).Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if haAnswers(1) {
		t.Error("Home Assistant is asked to listen for the second slot, which is xiaozhi's")
	}
	if !haAnswers(0) {
		t.Error("the first slot stopped being Home Assistant's because the second one named xiaozhi")
	}

	if err := config.Set().Voice().Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	if !haAnswers(0) {
		t.Error("a slot that named Home Assistant is not sent to it, with the switch on xiaozhi")
	}
	if haAnswers(1) {
		t.Error("the slot on xiaozhi is sent to Home Assistant")
	}
}

// The nearest-device arbitration asks the same question the turn would (CanAnswer): a device whose
// second word is xiaozhi's must not answer for that word, and must still answer for its own.
func TestCanAnswerFollowsTheSlotsBackend(t *testing.T) {
	backendSlotOn(t)
	standIn(t)
	v := wakeCallVoice()

	// Nothing set up on either side: no satellite, no xiaozhi session, so no word is answered here —
	// which is the state the arbitration is there to see.
	if v.CanAnswer(0) {
		t.Error("a device with no satellite and no client claims its first word")
	}
	if err := config.Set().Wake(1).Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if v.CanAnswer(1) {
		t.Error("a slot on xiaozhi with the client off claims its word")
	}
	if got := BackendAt(1); got != config.BackendXiaozhi {
		t.Errorf("the second slot is on %q, want xiaozhi", got)
	}
}

// The follow-up after a xiaozhi turn's reply is the setting of the slot that opened it, not the first
// slot's, and not at all once that slot is no longer xiaozhi's.
func TestTheFollowUpOfAXiaozhiTurnIsItsSlots(t *testing.T) {
	backendSlotOn(t)
	v := &Voice{}

	// The first slot, which is where a device with one word stands.
	if err := config.Set().Voice().Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(0).FollowUp(3); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).FollowUp(9); err != nil {
		t.Fatal(err)
	}
	if got := v.xiaozhiFollowUp(); got != 3*time.Second {
		t.Errorf("a turn on the first slot listens again for %v, want 3s", got)
	}

	// A turn the second slot opened: its own time, not the first slot's.
	v.xiaozhiSlot.Store(1)
	if got := v.xiaozhiFollowUp(); got != 9*time.Second {
		t.Errorf("a turn on the second slot listens again for %v, want 9s", got)
	}

	// With the switch on Home Assistant and the second slot on xiaozhi of its own, a turn on that slot
	// is still xiaozhi's: the slot decides, the switch does not.
	if err := config.Set().Wake(1).Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Voice().Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	if got := v.xiaozhiFollowUp(); got != 9*time.Second {
		t.Errorf("a turn on a slot of its own listened again for %v, want 9s", got)
	}

	// The slot moved off xiaozhi: nothing is listened for, whatever the switch says.
	if err := config.Set().Wake(1).Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	if got := v.xiaozhiFollowUp(); got != 0 {
		t.Errorf("a turn on a slot that is no longer xiaozhi's listened again for %v", got)
	}
}

// A device set to Home Assistant with one slot on xiaozhi has xiaozhi turns: the screen must not drop
// what they hear and answer, which is what it did while only the switch was asked about.
func TestTheScreenKeepsAXiaozhiTurnOnASlot(t *testing.T) {
	backendSlotOn(t)

	if XiaozhiAnywhere() {
		t.Fatal("a device with nothing on xiaozhi says xiaozhi answers")
	}
	if err := config.Set().Wake(1).Backend(config.BackendXiaozhi); err != nil {
		t.Fatal(err)
	}
	if !XiaozhiAnywhere() {
		t.Error("the screen would drop a xiaozhi turn on the second slot with the switch on Home Assistant")
	}
}

// A slot somebody named for Home Assistant is Home Assistant's to answer, whatever the direct brain
// can do: with Home Assistant away, a device that claimed the word anyway would win it from the others
// and then have to drop the turn.
func TestASlotForHomeAssistantIsRefusedWhileHomeAssistantIsAway(t *testing.T) {
	backendSlotOn(t)
	standIn(t)
	v := wakeCallVoice()
	if err := config.Set().Brain().Set(config.Brain{
		Mode: config.BrainDirect, STT: "stt", TTS: "tts", LLM: "llm",
	}); err != nil {
		t.Fatalf("turning the direct brain on: %v", err)
	}
	if !v.Ready() {
		t.Fatal("the direct brain is on and the device still says it cannot answer")
	}

	if err := config.Set().Wake(0).Backend(config.BackendHomeAssistant); err != nil {
		t.Fatal(err)
	}
	if v.CanAnswer(0) {
		t.Error("a slot named for Home Assistant claims its word with Home Assistant away")
	}

	// The same device still answers for a slot that follows it rather than naming Home Assistant.
	if err := config.Set().Wake(0).Backend(""); err != nil {
		t.Fatal(err)
	}
	if !v.CanAnswer(0) {
		t.Error("a slot that follows the direct brain is refused")
	}
}
