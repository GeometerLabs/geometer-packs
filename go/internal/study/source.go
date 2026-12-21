package study

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// ErrNoGroundedSource is returned when no approved offline snapshot or Wikipedia page matches a topic.
var ErrNoGroundedSource = errors.New("no approved source matches this topic")

// KeyTerm keeps technical vocabulary in English alongside a plain-language meaning.
type KeyTerm struct {
	Term          string            `json:"term"`
	SimpleMeaning map[string]string `json:"simpleMeaning"`
}

// Option is one multiple-choice button option (A, B, or C).
type Option struct {
	ID   string            `json:"id"`
	Text map[string]string `json:"text"`
}

// CheckQuestion is a deterministic MCQ strictly answerable from the grounded source.
type CheckQuestion struct {
	Index         int               `json:"index"` // 1..3
	Prompt        map[string]string `json:"prompt"`
	Options       []Option          `json:"options"`
	CorrectOption string            `json:"correctOption"`
	Explanation   map[string]string `json:"explanation"`
}

// SourceDocument is one approved, dated learning source (NCERT chapter, open textbook, or Wikipedia snapshot/page).
type SourceDocument struct {
	ID                string                       `json:"id"`
	Kind              string                       `json:"kind"` // "ncert" | "open-textbook" | "wikipedia"
	Title             string                       `json:"title"`
	TopicKeywords     []string                     `json:"topicKeywords"`
	GradeMin          int                          `json:"gradeMin"`
	GradeMax          int                          `json:"gradeMax"`
	SourceRef         string                       `json:"sourceRef"`    // URL or NCERT chapter reference
	RevisionDate      string                       `json:"revisionDate"` // YYYY-MM-DD or edition date
	License           string                       `json:"license"`
	Summary           string                       `json:"summary"`
	KeyTerms          []KeyTerm                    `json:"keyTerms"`
	Explanations      map[string]map[string]string `json:"explanations"` // language -> gradeBand ("5-7","8-10","11-12") -> text
	CheckQuestions    []CheckQuestion              `json:"checkQuestions"`
	FetchedFromOnline bool                         `json:"fetchedFromOnline,omitempty"`
}

// SourceLoader resolves topics against local offline JSON snapshots and (optionally) Wikimedia REST API.
type SourceLoader struct {
	docs         []SourceDocument
	byID         map[string]SourceDocument
	offlineOnly  bool
	allowOnline  bool
	wikiBaseURL  string
	httpClient   *http.Client
	networkCalls atomic.Int64
}

// NewSourceLoader loads all local JSON source files from sourcesDir (if non-empty).
func NewSourceLoader(settings Settings, httpClient *http.Client) (*SourceLoader, error) {
	allowOnline := !settings.OfflineOnly && settings.Explainer != nil && settings.Explainer.AllowOnlineWikipedia
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	l := &SourceLoader{
		byID:        map[string]SourceDocument{},
		offlineOnly: settings.OfflineOnly,
		allowOnline: allowOnline,
		wikiBaseURL: strings.TrimRight(settings.WikimediaBaseURL, "/"),
		httpClient:  httpClient,
	}
	if settings.SourcesDir != "" {
		if err := l.LoadDir(settings.SourcesDir); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// LoadDir reads every *.json snapshot in dir into the offline source index.
func (l *SourceLoader) LoadDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read sources dir %s: %w", dir, err)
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
			return fmt.Errorf("read source %s: %w", f, err)
		}
		var doc SourceDocument
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("decode source %s: %w", f, err)
		}
		if err := validateSourceDoc(doc); err != nil {
			return fmt.Errorf("invalid source %s: %w", f, err)
		}
		l.AddDocument(doc)
	}
	return nil
}

// AddDocument adds an in-memory grounded source document (useful in tests and embedded setups).
func (l *SourceLoader) AddDocument(doc SourceDocument) {
	if l.byID == nil {
		l.byID = map[string]SourceDocument{}
	}
	l.byID[doc.ID] = doc
	for i := range l.docs {
		if l.docs[i].ID == doc.ID {
			l.docs[i] = doc
			return
		}
	}
	l.docs = append(l.docs, doc)
}

// Count returns how many offline source documents are loaded.
func (l *SourceLoader) Count() int {
	return len(l.docs)
}

// NetworkCalls returns how many live Wikimedia HTTP calls this loader has made.
func (l *SourceLoader) NetworkCalls() int64 {
	return l.networkCalls.Load()
}

// GetByID fetches a previously indexed or cached source document by ID.
func (l *SourceLoader) GetByID(id string) (SourceDocument, bool) {
	doc, ok := l.byID[id]
	return doc, ok
}

// Lookup finds a grounded source matching query.
// Local offline snapshots are checked first (zero network calls).
// Only if no local snapshot matches AND online Wikipedia is enabled does it query Wikimedia REST API.
func (l *SourceLoader) Lookup(ctx context.Context, query string) (SourceDocument, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return SourceDocument{}, ErrNoGroundedSource
	}

	// 1. Check offline snapshots deterministically (zero network calls).
	bestIdx := -1
	bestScore := 0
	for i, doc := range l.docs {
		score := matchScore(q, doc)
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return l.docs[bestIdx], nil
	}

	// 2. If offlineOnly or online Wikipedia disabled, refuse cleanly with zero network calls.
	if l.offlineOnly || !l.allowOnline || l.wikiBaseURL == "" {
		return SourceDocument{}, ErrNoGroundedSource
	}

	// 3. Optional Wikimedia REST API summary lookup.
	doc, err := l.fetchWikipedia(ctx, query)
	if err != nil {
		return SourceDocument{}, ErrNoGroundedSource
	}
	l.AddDocument(doc)
	return doc, nil
}

func matchScore(queryLower string, doc SourceDocument) int {
	score := 0
	titleLower := strings.ToLower(doc.Title)
	if queryLower == titleLower || queryLower == strings.ToLower(doc.ID) {
		return 100
	}
	if strings.Contains(queryLower, titleLower) || strings.Contains(titleLower, queryLower) {
		if len(queryLower) >= 4 {
			score += 40
		}
	}
	for _, kw := range doc.TopicKeywords {
		kwl := strings.ToLower(strings.TrimSpace(kw))
		if kwl == "" {
			continue
		}
		if queryLower == kwl {
			score += 60
		} else if strings.Contains(queryLower, kwl) {
			score += 25
		}
	}
	return score
}

type wikiSummaryResponse struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Extract     string `json:"extract"`
	Timestamp   string `json:"timestamp"`
	ContentURLs struct {
		Desktop struct {
			Page string `json:"page"`
		} `json:"desktop"`
	} `json:"content_urls"`
}

func (l *SourceLoader) fetchWikipedia(ctx context.Context, query string) (SourceDocument, error) {
	l.networkCalls.Add(1)
	slug := strings.ReplaceAll(strings.TrimSpace(query), " ", "_")
	endpoint := l.wikiBaseURL + "/page/summary/" + url.PathEscape(slug)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return SourceDocument{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "GeometerStudyExplainer/0.1 (education; grounded)")

	resp, err := l.httpClient.Do(req)
	if err != nil {
		return SourceDocument{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return SourceDocument{}, fmt.Errorf("wikimedia status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return SourceDocument{}, err
	}
	var w wikiSummaryResponse
	if err := json.Unmarshal(body, &w); err != nil {
		return SourceDocument{}, err
	}
	if strings.TrimSpace(w.Title) == "" || strings.TrimSpace(w.Extract) == "" {
		return SourceDocument{}, ErrNoGroundedSource
	}

	revDate := strings.TrimSpace(w.Timestamp)
	if len(revDate) >= 10 {
		revDate = revDate[:10]
	}
	if revDate == "" {
		revDate = "unknown-revision"
	}
	pageURL := w.ContentURLs.Desktop.Page
	if pageURL == "" {
		pageURL = "https://en.wikipedia.org/wiki/" + url.PathEscape(strings.ReplaceAll(w.Title, " ", "_"))
	}

	terms := extractKeyTermsFromWiki(w.Title, w.Description)
	questions := buildWikiCheckQuestions(w.Title, w.Description, w.Extract, revDate)

	docID := "wiki-" + strings.ToLower(strings.ReplaceAll(w.Title, " ", "-"))
	return SourceDocument{
		ID:                docID,
		Kind:              "wikipedia",
		Title:             w.Title,
		TopicKeywords:     []string{strings.ToLower(w.Title)},
		GradeMin:          5,
		GradeMax:          12,
		SourceRef:         pageURL,
		RevisionDate:      revDate,
		License:           "CC-BY-SA 4.0",
		Summary:           w.Extract,
		KeyTerms:          terms,
		CheckQuestions:    questions,
		FetchedFromOnline: true,
	}, nil
}

func extractKeyTermsFromWiki(title, desc string) []KeyTerm {
	meaning := desc
	if meaning == "" {
		meaning = "Main topic from the fetched Wikipedia article"
	}
	return []KeyTerm{
		{
			Term: title,
			SimpleMeaning: map[string]string{
				"en": meaning,
				"hi": meaning,
				"kn": meaning,
				"ml": meaning,
			},
		},
	}
}

func buildWikiCheckQuestions(title, desc, extract, revDate string) []CheckQuestion {
	firstSentence := extract
	if idx := strings.Index(extract, "."); idx > 15 {
		firstSentence = strings.TrimSpace(extract[:idx+1])
	}
	shortFact := desc
	if shortFact == "" {
		shortFact = firstSentence
	}
	return []CheckQuestion{
		{
			Index: 1,
			Prompt: map[string]string{
				"en": fmt.Sprintf("According to the fetched Wikipedia section, what is %s?", title),
				"hi": fmt.Sprintf("लाए गए Wikipedia अंश के अनुसार, %s क्या है?", title),
				"kn": fmt.Sprintf("ತಂದಿರುವ Wikipedia ಭಾಗದ ಪ್ರಕಾರ, %s ಎಂದರೇನು?", title),
				"ml": fmt.Sprintf("ലഭിച്ച Wikipedia ഭാഗം അനുസരിച്ച്, %s എന്താണ്?", title),
			},
			Options: []Option{
				{ID: "A", Text: map[string]string{"en": shortFact, "hi": shortFact, "kn": shortFact, "ml": shortFact}},
				{ID: "B", Text: map[string]string{"en": "An unverified opinion outside this page", "hi": "इस पृष्ठ के बाहर की असत्यापित राय", "kn": "ಈ ಪುಟದ ಹೊರಗಿನ ಪರಿಶೀಲಿಸದ ಅಭಿಪ್ರಾಯ", "ml": "ഈ പേജിന് പുറത്തുള്ള സ്ഥിരീകരിക്കാത്ത അഭിപ്രായം"}},
				{ID: "C", Text: map[string]string{"en": "Not mentioned in the fetched section", "hi": "लाए गए अंश में उल्लेख नहीं है", "kn": "ತಂದಿರುವ ಭಾಗದಲ್ಲಿ ಉಲ್ಲೇಖವಿಲ್ಲ", "ml": "ലഭിച്ച ഭാഗത്ത് പരാമർശിച്ചിട്ടില്ല"}},
			},
			CorrectOption: "A",
			Explanation: map[string]string{
				"en": fmt.Sprintf("The fetched Wikipedia summary states: %s", firstSentence),
				"hi": fmt.Sprintf("लाए गए Wikipedia सारांश में लिखा है: %s", firstSentence),
				"kn": fmt.Sprintf("ತಂದಿರುವ Wikipedia ಸಾರಾಂಶವು ಹೀಗೆ ಹೇಳುತ್ತದೆ: %s", firstSentence),
				"ml": fmt.Sprintf("ലഭിച്ച Wikipedia സംഗ്രഹം പറയുന്നത്: %s", firstSentence),
			},
		},
		{
			Index: 2,
			Prompt: map[string]string{
				"en": fmt.Sprintf("Which source grounds this explanation of %s?", title),
				"hi": fmt.Sprintf("%s की यह व्याख्या किस स्रोत पर आधारित है?", title),
				"kn": fmt.Sprintf("%s ಕುರಿತ ಈ ವಿವರಣೆ ಯಾವ ಮೂಲವನ್ನು ಆಧರಿಸಿದೆ?", title),
				"ml": fmt.Sprintf("%s-ന്റെ ഈ വിശദീകരണം ഏത് ഉറവിടത്തെ അടിസ്ഥാനമാക്കിയുള്ളതാണ്?", title),
			},
			Options: []Option{
				{ID: "A", Text: map[string]string{"en": "A random social-media post", "hi": "कोई यादृच्छिक सोशल मीडिया पोस्ट", "kn": "ಯಾವುದೋ ಸೋಶಿಯಲ್ ಮೀಡಿಯಾ ಪೋಸ್ಟ್", "ml": "ഏതോ സോഷ്യൽ മീഡിയ പോസ്റ്റ്"}},
				{ID: "B", Text: map[string]string{"en": fmt.Sprintf("Wikipedia: %s (revision %s)", title, revDate), "hi": fmt.Sprintf("Wikipedia: %s (संस्करण %s)", title, revDate), "kn": fmt.Sprintf("Wikipedia: %s (ಆವೃತ್ತಿ %s)", title, revDate), "ml": fmt.Sprintf("Wikipedia: %s (പതിപ്പ് %s)", title, revDate)}},
				{ID: "C", Text: map[string]string{"en": "An ungrounded guess", "hi": "बिना स्रोत का अनुमान", "kn": "ಮೂಲವಿಲ್ಲದ ಊಹೆ", "ml": "ഉറവിടമില്ലാത്ത ഊഹം"}},
			},
			CorrectOption: "B",
			Explanation: map[string]string{
				"en": fmt.Sprintf("Every explanation is grounded to Wikipedia: %s (revision %s).", title, revDate),
				"hi": fmt.Sprintf("यह व्याख्या Wikipedia: %s (संस्करण %s) पर आधारित है।", title, revDate),
				"kn": fmt.Sprintf("ಈ ವಿವರಣೆ Wikipedia: %s (ಆವೃತ್ತಿ %s) ಮೇಲೆ ಆಧಾರಿತವಾಗಿದೆ.", title, revDate),
				"ml": fmt.Sprintf("ഈ വിശദീകരണം Wikipedia: %s (പതിപ്പ് %s) അടിസ്ഥാനമാക്കിയുള്ളതാണ്.", title, revDate),
			},
		},
		{
			Index: 3,
			Prompt: map[string]string{
				"en": fmt.Sprintf("Does the fetched %s section match the key English term '%s'?", title, title),
				"hi": fmt.Sprintf("क्या लाया गया अंश मुख्य अंग्रेजी शब्द '%s' से मेल खाता है?", title),
				"kn": fmt.Sprintf("ತಂದಿರುವ ಭಾಗವು ಮುಖ್ಯ ಇಂಗ್ಲಿಷ್ ಪದ '%s' ಗೆ ಹೊಂದಿಕೆಯಾಗುತ್ತದೆಯೇ?", title),
				"ml": fmt.Sprintf("ലഭിച്ച ഭാഗം പ്രധാന ഇംഗ്ലീഷ് പദമായ '%s'-മായി പൊരുത്തപ്പെടുന്നുണ്ടോ?", title),
			},
			Options: []Option{
				{ID: "A", Text: map[string]string{"en": "No, technical terms are removed", "hi": "नहीं, तकनीकी शब्द हटा दिए गए हैं", "kn": "ಇಲ್ಲ, ತಾಂತ್ರಿಕ ಪದಗಳನ್ನು ತೆಗೆಯಲಾಗಿದೆ", "ml": "ഇല്ല, സാങ്കേതിക പദങ്ങൾ നീക്കം ചെയ്തിരിക്കുന്നു"}},
				{ID: "B", Text: map[string]string{"en": "Only for Class 12", "hi": "केवल कक्षा 12 के लिए", "kn": "12ನೇ ತರಗತಿಗೆ ಮಾತ್ರ", "ml": "ക്ലാസ് 12-ന് മാത്രം"}},
				{ID: "C", Text: map[string]string{"en": "Yes, key English terms are kept side-by-side", "hi": "हाँ, मुख्य अंग्रेजी शब्द साथ में रखे गए हैं", "kn": "ಹೌದು, ಮುಖ್ಯ ಇಂಗ್ಲಿಷ್ ಪದಗಳನ್ನು ಜೊತೆಗೆ ಇರಿಸಲಾಗಿದೆ", "ml": "അതെ, പ്രധാന ഇംഗ്ലീഷ് പദങ്ങൾ ഒപ്പം ചേർത്തിട്ടുണ്ട്"}},
			},
			CorrectOption: "C",
			Explanation: map[string]string{
				"en": "Key technical terms stay in English side-by-side so students learn real vocabulary.",
				"hi": "मुख्य तकनीकी शब्द अंग्रेजी में साथ रखे जाते हैं ताकि छात्र सही शब्दावली सीख सकें।",
				"kn": "ವಿದ್ಯಾರ್ಥಿಗಳು ಸರಿಯಾದ ಪದಗಳನ್ನು ಕಲಿಯಲು ಮುಖ್ಯ ತಾಂತ್ರಿಕ ಪದಗಳನ್ನು ಇಂಗ್ಲಿಷ್‌ನಲ್ಲಿ ಜೊತೆಗೆ ಇಡಲಾಗುತ್ತದೆ.",
				"ml": "വിദ്യാർത്ഥികൾ ശരിയായ പദാവലി പഠിക്കാൻ പ്രധാന സാങ്കേതിക പദങ്ങൾ ഇംഗ്ലീഷിൽ ഒപ്പം സൂക്ഷിക്കുന്നു.",
			},
		},
	}
}

func validateSourceDoc(doc SourceDocument) error {
	if strings.TrimSpace(doc.ID) == "" {
		return errors.New("source id is required")
	}
	if strings.TrimSpace(doc.Title) == "" {
		return errors.New("source title is required")
	}
	if strings.TrimSpace(doc.SourceRef) == "" {
		return errors.New("sourceRef (URL or chapter) is required")
	}
	if strings.TrimSpace(doc.RevisionDate) == "" {
		return errors.New("revisionDate is required")
	}
	if len(doc.CheckQuestions) != 3 {
		return fmt.Errorf("source %s must have exactly 3 checkQuestions, got %d", doc.ID, len(doc.CheckQuestions))
	}
	return nil
}
