package study

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PromptType distinguishes deterministic button MCQs from bounded rewrite exercises.
const (
	PromptMCQ     = "mcq"
	PromptRewrite = "rewrite"
)

// PracticePrompt is one of the 5 prompts in a daily Everyday English lesson.
type PracticePrompt struct {
	Index          int               `json:"index"` // 1..5
	Type           string            `json:"type"`  // "mcq" or "rewrite"
	Scenario       map[string]string `json:"scenario"`
	Question       string            `json:"question"`
	Options        []Option          `json:"options,omitempty"`
	CorrectOption  string            `json:"correctOption,omitempty"`
	Explanation    map[string]string `json:"explanation,omitempty"`
	RewritePrompt  string            `json:"rewritePrompt,omitempty"`
	SampleDraft    string            `json:"sampleDraft,omitempty"`
	CleanVersion   string            `json:"cleanVersion,omitempty"`
	Rule           string            `json:"rule,omitempty"`
	TargetKeywords []string          `json:"targetKeywords,omitempty"`
}

// PracticeLesson is one 10-minute daily lesson inside a versioned pack (5 prompts: 4 MCQs + 1 rewrite).
type PracticeLesson struct {
	LessonNumber int              `json:"lessonNumber"`
	Title        string           `json:"title"`
	Prompts      []PracticePrompt `json:"prompts"`
}

// PracticePack is a curated, versioned English practice pack.
type PracticePack struct {
	ID          string           `json:"id"`
	Version     string           `json:"version"`
	Title       string           `json:"title"`
	Goal        string           `json:"goal"`
	UpdatedDate string           `json:"updatedDate"`
	Lessons     []PracticeLesson `json:"lessons"`
}

// PackLoader loads curated versioned practice packs from disk (packs/*.json).
type PackLoader struct {
	packs []PracticePack
	byID  map[string]PracticePack
}

// NewPackLoader loads all *.json practice packs from packsDir (if non-empty).
func NewPackLoader(packsDir string) (*PackLoader, error) {
	pl := &PackLoader{byID: map[string]PracticePack{}}
	if packsDir != "" {
		if err := pl.LoadDir(packsDir); err != nil {
			return nil, err
		}
	}
	return pl, nil
}

// LoadDir reads every *.json practice pack in dir.
func (pl *PackLoader) LoadDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read packs dir %s: %w", dir, err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return fmt.Errorf("read pack %s: %w", f, err)
		}
		var pack PracticePack
		if err := json.Unmarshal(raw, &pack); err != nil {
			return fmt.Errorf("decode pack %s: %w", f, err)
		}
		if err := validatePracticePack(pack); err != nil {
			return fmt.Errorf("invalid pack %s: %w", f, err)
		}
		pl.AddPack(pack)
	}
	return nil
}

// AddPack registers a curated pack in memory.
func (pl *PackLoader) AddPack(pack PracticePack) {
	if pl.byID == nil {
		pl.byID = map[string]PracticePack{}
	}
	pl.byID[pack.ID] = pack
	for i := range pl.packs {
		if pl.packs[i].ID == pack.ID {
			pl.packs[i] = pack
			return
		}
	}
	pl.packs = append(pl.packs, pack)
}

// Get retrieves a pack by ID.
func (pl *PackLoader) Get(id string) (PracticePack, bool) {
	p, ok := pl.byID[strings.TrimSpace(id)]
	return p, ok
}

// List returns all loaded packs in deterministic order.
func (pl *PackLoader) List() []PracticePack {
	out := make([]PracticePack, len(pl.packs))
	copy(out, pl.packs)
	return out
}

// Count returns the number of loaded packs.
func (pl *PackLoader) Count() int {
	return len(pl.packs)
}

func validatePracticePack(pack PracticePack) error {
	if strings.TrimSpace(pack.ID) == "" {
		return errors.New("pack id is required")
	}
	if strings.TrimSpace(pack.Version) == "" {
		return errors.New("pack version is required")
	}
	if len(pack.Lessons) == 0 {
		return fmt.Errorf("pack %s must have at least 1 lesson", pack.ID)
	}
	for _, lesson := range pack.Lessons {
		if len(lesson.Prompts) != 5 {
			return fmt.Errorf("pack %s lesson %d must have exactly 5 prompts (4 MCQ + 1 rewrite), got %d", pack.ID, lesson.LessonNumber, len(lesson.Prompts))
		}
		mcqs, rewrites := 0, 0
		for _, p := range lesson.Prompts {
			switch p.Type {
			case PromptMCQ:
				mcqs++
				if len(p.Options) < 2 || strings.TrimSpace(p.CorrectOption) == "" {
					return fmt.Errorf("pack %s lesson %d prompt %d invalid MCQ", pack.ID, lesson.LessonNumber, p.Index)
				}
			case PromptRewrite:
				rewrites++
				if strings.TrimSpace(p.CleanVersion) == "" || strings.TrimSpace(p.Rule) == "" {
					return fmt.Errorf("pack %s lesson %d prompt %d invalid rewrite prompt", pack.ID, lesson.LessonNumber, p.Index)
				}
			default:
				return fmt.Errorf("pack %s lesson %d prompt %d unknown type %q", pack.ID, lesson.LessonNumber, p.Index, p.Type)
			}
		}
		if mcqs != 4 || rewrites != 1 {
			return fmt.Errorf("pack %s lesson %d must have 4 mcq and 1 rewrite prompt, got %d mcq and %d rewrite", pack.ID, lesson.LessonNumber, mcqs, rewrites)
		}
	}
	return nil
}
