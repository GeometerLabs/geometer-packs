// Package study implements W3.3 Study explainer (Wikipedia & NCERT) and W3.4 Everyday English practice.
//
// Hard invariants enforced in Go code (outside any model):
//   - Strict source grounding for Study Explainer: refuses cleanly if no approved source matches.
//   - Mandatory source footer on every explanation (title, url/chapter, revision_date).
//   - Parent-facing consent gate for under-18 learners (DPDP Act s. 2(f) & s. 9).
//   - Zero ads, zero profiling, zero behavioural tracking columns or fields.
//   - Hard per-user daily message & token budget caps (graceful limit or button-only fallback).
//   - Idempotent English session accounting in SQLite (retries/duplicate webhooks never double-count).
//   - Honest completion notes ("Completed N practice sessions" — never fluency/certification/job claims).
//   - STOP immediately ends active sessions and halts all future messages and daily nudges.
package study

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Supported modes.
const (
	ModeExplainer = "explainer"
	ModeEnglish   = "english"
)

// Supported languages: English, Hindi, Kannada, Malayalam.
var SupportedLanguages = []string{"en", "hi", "kn", "ml"}

// Settings configures one study-explainer or english-practice deployment.
type Settings struct {
	Name             string             `json:"name"`
	Mode             string             `json:"mode"` // "explainer" or "english"
	Languages        []string           `json:"languages"`
	Timezone         string             `json:"timezone"`
	OfflineOnly      bool               `json:"offlineOnly"`
	SourcesDir       string             `json:"sourcesDir,omitempty"`
	PacksDir         string             `json:"packsDir,omitempty"`
	WikimediaBaseURL string             `json:"wikimediaBaseUrl,omitempty"`
	DailyBudget      DailyBudgetConfig  `json:"dailyBudget"`
	Explainer        *ExplainerSettings `json:"explainer,omitempty"`
	English          *EnglishSettings   `json:"english,omitempty"`
}

// DailyBudgetConfig caps per-user daily usage so hosting stays near-zero cost.
type DailyBudgetConfig struct {
	MaxMessagesPerDay      int `json:"maxMessagesPerDay"`
	MaxTokensPerDay        int `json:"maxTokensPerDay"`
	MaxRewriteTokensPerDay int `json:"maxRewriteTokensPerDay"`
}

// ExplainerSettings holds grade bounds and minor consent policy for Study Explainer.
type ExplainerSettings struct {
	MinGrade                     int  `json:"minGrade"`
	MaxGrade                     int  `json:"maxGrade"`
	RequireParentConsentUnderAge int  `json:"requireParentConsentUnderAge"`
	AllowOnlineWikipedia         bool `json:"allowOnlineWikipedia"`
}

// EnglishSettings holds schedule and pack defaults for Everyday English Practice.
type EnglishSettings struct {
	DailyNudgeHour               int    `json:"dailyNudgeHour"` // 0-23 in local timezone
	DefaultPackID                string `json:"defaultPackId"`
	AdultFirst                   bool   `json:"adultFirst"`
	RequireParentConsentUnderAge int    `json:"requireParentConsentUnderAge"`
}

// ForbiddenTrackingKeys lists field names rejected anywhere in settings or stored records.
var ForbiddenTrackingKeys = []string{
	"ad_id", "adid", "advertising", "ads",
	"profile", "profiling", "behaviour", "behavior",
	"tracking", "tracker", "analytics", "telemetry",
	"fingerprint", "segment", "targeting", "interest_score",
	"clicks", "dwell_time", "device_id", "ip_address", "geo_location",
}

// DefaultExplainerSettings returns safe defaults for Study Explainer.
func DefaultExplainerSettings() Settings {
	return Settings{
		Name:             "Village Study Desk",
		Mode:             ModeExplainer,
		Languages:        []string{"en", "hi", "kn", "ml"},
		Timezone:         "Asia/Kolkata",
		OfflineOnly:      true,
		WikimediaBaseURL: "https://en.wikipedia.org/api/rest_v1",
		DailyBudget: DailyBudgetConfig{
			MaxMessagesPerDay:      20,
			MaxTokensPerDay:        2000,
			MaxRewriteTokensPerDay: 0,
		},
		Explainer: &ExplainerSettings{
			MinGrade:                     5,
			MaxGrade:                     12,
			RequireParentConsentUnderAge: 18,
			AllowOnlineWikipedia:         false,
		},
	}
}

// DefaultEnglishSettings returns safe defaults for Everyday English Practice.
func DefaultEnglishSettings() Settings {
	return Settings{
		Name:        "Town Everyday English",
		Mode:        ModeEnglish,
		Languages:   []string{"en", "hi", "kn", "ml"},
		Timezone:    "Asia/Kolkata",
		OfflineOnly: true,
		DailyBudget: DailyBudgetConfig{
			MaxMessagesPerDay:      25,
			MaxTokensPerDay:        1200,
			MaxRewriteTokensPerDay: 180,
		},
		English: &EnglishSettings{
			DailyNudgeHour:               9,
			DefaultPackID:                "workplace-emails",
			AdultFirst:                   true,
			RequireParentConsentUnderAge: 18,
		},
	}
}

// LoadSettings reads and validates a JSON settings file, resolving relative dirs against the file's folder.
func LoadSettings(path string) (Settings, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Settings{}, fmt.Errorf("read settings %s: %w", path, err)
	}
	return ParseSettings(raw, filepath.Dir(path))
}

// ParseSettings decodes raw JSON settings and enforces all schema and anti-tracking rules.
func ParseSettings(raw []byte, baseDir string) (Settings, error) {
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Settings{}, fmt.Errorf("invalid settings JSON: %w", err)
	}
	if bad := findForbiddenKeys(probe, ""); len(bad) > 0 {
		return Settings{}, fmt.Errorf("settings contain forbidden tracking/profiling/ad keys: %s", strings.Join(bad, ", "))
	}

	var s Settings
	if err := json.Unmarshal(raw, &s); err != nil {
		return Settings{}, fmt.Errorf("decode settings: %w", err)
	}
	if s.Timezone == "" {
		s.Timezone = "Asia/Kolkata"
	}
	if len(s.Languages) == 0 {
		s.Languages = []string{"en", "hi", "kn", "ml"}
	}
	if s.WikimediaBaseURL == "" {
		s.WikimediaBaseURL = "https://en.wikipedia.org/api/rest_v1"
	}
	if s.Mode == ModeExplainer && s.Explainer == nil {
		s.Explainer = DefaultExplainerSettings().Explainer
	}
	if s.Mode == ModeEnglish && s.English == nil {
		s.English = DefaultEnglishSettings().English
	}
	if baseDir != "" {
		if s.SourcesDir != "" && !filepath.IsAbs(s.SourcesDir) {
			s.SourcesDir = filepath.Join(baseDir, s.SourcesDir)
		}
		if s.PacksDir != "" && !filepath.IsAbs(s.PacksDir) {
			s.PacksDir = filepath.Join(baseDir, s.PacksDir)
		}
	}
	if err := ValidateSettings(s); err != nil {
		return Settings{}, err
	}
	return s, nil
}

// ValidateSettings checks that settings obey all domain, DPDP, and budget bounds.
func ValidateSettings(s Settings) error {
	if strings.TrimSpace(s.Name) == "" {
		return errors.New("settings.name is required")
	}
	if s.Mode != ModeExplainer && s.Mode != ModeEnglish {
		return fmt.Errorf("settings.mode must be %q or %q, got %q", ModeExplainer, ModeEnglish, s.Mode)
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		return fmt.Errorf("invalid timezone %q: %w", s.Timezone, err)
	}
	if len(s.Languages) == 0 {
		return errors.New("settings.languages must include at least one language")
	}
	for _, lang := range s.Languages {
		if !IsSupportedLanguage(lang) {
			return fmt.Errorf("unsupported language %q (allowed: en, hi, kn, ml)", lang)
		}
	}
	if s.DailyBudget.MaxMessagesPerDay < 1 {
		return errors.New("settings.dailyBudget.maxMessagesPerDay must be >= 1")
	}
	if s.DailyBudget.MaxTokensPerDay < 0 {
		return errors.New("settings.dailyBudget.maxTokensPerDay must be >= 0")
	}
	if s.DailyBudget.MaxRewriteTokensPerDay < 0 {
		return errors.New("settings.dailyBudget.maxRewriteTokensPerDay must be >= 0")
	}
	if s.Mode == ModeExplainer {
		if s.Explainer == nil {
			return errors.New("settings.explainer is required in explainer mode")
		}
		if s.Explainer.MinGrade < 5 || s.Explainer.MaxGrade > 12 || s.Explainer.MinGrade > s.Explainer.MaxGrade {
			return fmt.Errorf("explainer grade range must be within 5..12, got %d..%d", s.Explainer.MinGrade, s.Explainer.MaxGrade)
		}
		if s.Explainer.RequireParentConsentUnderAge < 18 {
			return errors.New("explainer requireParentConsentUnderAge must be at least 18 (DPDP minor protection)")
		}
	}
	if s.Mode == ModeEnglish {
		if s.English == nil {
			return errors.New("settings.english is required in english mode")
		}
		if s.English.DailyNudgeHour < 0 || s.English.DailyNudgeHour > 23 {
			return fmt.Errorf("english dailyNudgeHour must be 0..23, got %d", s.English.DailyNudgeHour)
		}
		if s.English.RequireParentConsentUnderAge < 18 {
			return errors.New("english requireParentConsentUnderAge must be at least 18 (DPDP minor protection)")
		}
	}
	return nil
}

// IsSupportedLanguage returns true if lang is one of en, hi, kn, ml.
func IsSupportedLanguage(lang string) bool {
	for _, l := range SupportedLanguages {
		if l == lang {
			return true
		}
	}
	return false
}

func (s Settings) location() *time.Location {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}

func (s Settings) consentAgeThreshold() int {
	if s.Mode == ModeExplainer && s.Explainer != nil && s.Explainer.RequireParentConsentUnderAge >= 18 {
		return s.Explainer.RequireParentConsentUnderAge
	}
	if s.Mode == ModeEnglish && s.English != nil && s.English.RequireParentConsentUnderAge >= 18 {
		return s.English.RequireParentConsentUnderAge
	}
	return 18
}

func findForbiddenKeys(v any, prefix string) []string {
	var found []string
	switch m := v.(type) {
	case map[string]any:
		for k, val := range m {
			lk := strings.ToLower(strings.TrimSpace(k))
			full := k
			if prefix != "" {
				full = prefix + "." + k
			}
			for _, bad := range ForbiddenTrackingKeys {
				if lk == bad || strings.Contains(lk, "tracking") || strings.Contains(lk, "profiling") || strings.Contains(lk, "advertis") {
					found = append(found, full)
					break
				}
			}
			found = append(found, findForbiddenKeys(val, full)...)
		}
	case []any:
		for i, item := range m {
			found = append(found, findForbiddenKeys(item, fmt.Sprintf("%s[%d]", prefix, i))...)
		}
	}
	return found
}
