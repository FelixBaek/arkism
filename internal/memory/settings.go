package memory

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
)

var warnedSettings sync.Map

// WarnSetting tells the log, once for each setting, that its value has no effect. It takes what the setting must be
// and never the value, which may be a secret in the wrong place.
func WarnSetting(name, must string) {
	if _, before := warnedSettings.LoadOrStore(name, true); !before {
		slog.Warn(name + " must be " + must)
	}
}

// SettingIn is an optional setting from low to high. One that lies outside, or that parse cannot read, stops no
// server: the log names it and the fallback holds.
func SettingIn[T cmp.Ordered](name string, low, high, fallback T, parse func(string) (T, error)) T {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := parse(raw)
	if err != nil || !(value >= low && value <= high) { // not a number is outside too
		WarnSetting(name, fmt.Sprintf("from %v to %v; the default is used", low, high))
		return fallback
	}
	return value
}

// ParseFraction reads a decimal number for SettingIn.
func ParseFraction(raw string) (float64, error) { return strconv.ParseFloat(raw, 64) }

// settingAuto is a setting under which the server changes something on its own, unless it holds the word that leaves
// it to a person. Whoever writes off, or misspells that word, does not want the change: any other word counts as it.
func settingAuto(name, byHand string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "", "auto", "on", "1", "true":
		return true
	case byHand:
	default:
		WarnSetting(name, "auto or "+byHand+"; it counts as "+byHand)
	}
	return false
}

// CheckSettings reads the settings of this package that are otherwise read when they are needed, so that the log
// names a wrong one at the start.
func CheckSettings() {
	dreamConfig()
	archiveConfig()
	autoPromoteConfidence()
	instantUndoWindow()
	reconcileTimeout()
	reconcileSimilarity("")
	settingAuto("MEMORY_DREAM_SKILLS", "review")
	serverAutoDerive()
	serverLaneWeights()
	skillCanaryEvalEvery()
}
