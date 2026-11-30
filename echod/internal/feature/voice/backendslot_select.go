package voice

import (
	"fmt"
	"log/slog"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// Assistant on wake word is a select for each wake word, on its assistant's own sub-device beside the
// slot's other settings: the device's own assistant, Home Assistant, or xiaozhi (WakeWord.Backend).
//
// It is what makes the two words reach two assistants without a settings file and without a terminal:
// the device's own row above says who answers by default, and this says which slot is the exception.
//
// Follow the device is the first option and the default, so a slot nobody has chosen for is the slot it
// was before this existed and the row above still moves it. The two named options are that row's own
// words (config.Labels), so a choice made on one row and one made on the other read the same.
//
// Home Assistant reads a select's options once per connection and these never change, so unlike Call on
// wake word nothing here asks for a new connection when a slot's choice moves.

// backendSlotFollow is the option for the device's own assistant: the slot follows the switch.
const backendSlotFollow = "Same as the device"

type backendSlotSelects struct {
	once sync.Once
	sels []*esphome.Select
}

// backendSlotOptions is what a slot's select offers.
func backendSlotOptions() []string {
	return append([]string{backendSlotFollow}, config.Labels(config.VoiceBackends())...)
}

// backendSlotOption is the option for what a slot has chosen.
func backendSlotOption(b config.VoiceBackend) string {
	if b == "" {
		return backendSlotFollow
	}
	return b.Settle().Label()
}

// backendSlotSelects builds the selects once, with what is saved now.
func (v *Voice) backendSlotSelects() []*esphome.Select {
	s := &v.backendSlots
	s.once.Do(func() {
		for n := range wakeword.Slots {
			chosen := config.Get().Wake.Slot(n).Backend
			sel := &esphome.Select{
				Base: esphome.Base{
					ObjectID: fmt.Sprintf("wake_backend_%d", n+1),
					DeviceID: component.AssistantDevice(n),
					Name:     "Assistant on wake word",
					Icon:     "mdi:account-voice",
					Category: esphome.CategoryConfig,
				},
				Options: backendSlotOptions(),
			}
			sel.Set(backendSlotOption(chosen))
			sel.OnCommand = func(o string) { v.chooseSlotBackend(n, o) }
			s.sels = append(s.sels, sel)
		}
	})
	return s.sels
}

// chooseSlotBackend is an option chosen in a slot's select. A refused choice is logged and the select
// goes back to what is saved, as Call on wake word does: the writer is the one place that decides what a
// slot can be, and a slot set for realtime voice or to call a contact refuses an assistant of its own.
//
// The row is shown what is saved either way, and on a choice that was saved that is the choice itself:
// the select is what Home Assistant shows of the slot, so it follows the config rather than the tap that
// asked for it — the two differ exactly when the write failed.
func (v *Voice) chooseSlotBackend(n int, o string) {
	chosen := config.BackendHomeAssistant
	switch o {
	case backendSlotFollow:
		chosen = ""
	case config.BackendXiaozhi.Label():
		chosen = config.BackendXiaozhi
	case config.BackendHomeAssistant.Label():
	default:
		slog.Warn("unknown assistant on a wake word", "slot", n+1, "value", o)
		v.showSlotBackends()
		return
	}
	if err := config.Set().Wake(n).Backend(chosen); err != nil {
		slog.Warn("assistant on wake word not chosen", "slot", n+1, "err", err)
		v.showSlotBackends()
		return
	}
	slog.Info("setting changed", "setting", fmt.Sprintf("wake_backend_%d", n+1), "value", o)
	v.showSlotBackends()
}

// showSlotBackends shows each select what is saved, for a choice made elsewhere or refused here.
func (v *Voice) showSlotBackends() {
	for n, sel := range v.backendSlots.sels {
		sel.Set(backendSlotOption(config.Get().Wake.Slot(n).Backend))
	}
}
