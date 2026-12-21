"""Unit tests for WFST / Hotword Prefix-Trie Contextual Biasing (A4).

Verifies:
(a) CTC prefix beam search + HotwordWFST rescues shop-specific regional item/village names when
    acoustic log-probabilities are slightly ambiguous (SentencePiece subword + char-level vocabs,
    Latin + Devanagari/Indic scripts).
(b) Unrelated utterances and shared-prefix mismatches are NOT corrupted into hotwords because of
    WFST failure-arc potential cancellation and end-of-utterance finalization.
(c) `sanitize_phrases` enforces 64-item and 40-char bounds, strips control chars/newlines, and deduplicates.
(d) `format_whisper_prompt`, `build_whisper_gbnf`, and `build_whisper_cmd` produce valid bounded output.
(e) `/stt` HTTP handler and `IndicConformer._decode` accept & forward `phrases` cleanly while keeping
    behavior identical when `phrases` is omitted.
"""
from __future__ import annotations

import json
import math
import shutil
import unittest
from urllib.parse import quote

from geometer_speech.wfst_bias import (
    DEFAULT_BETA,
    MAX_BETA,
    MAX_PHRASE_CHARS,
    MAX_PHRASES,
    HotwordWFST,
    build_whisper_gbnf,
    clamp_beta,
    ctc_prefix_beam_search,
    format_whisper_prompt,
    parse_phrases_field,
    sanitize_phrases,
)

try:
    import numpy as np
except ImportError:  # allow pure-Python WFST tests to run even without numpy installed
    np = None  # type: ignore[assignment]


def _make_log_probs(frame_probs: list[dict[int, float]], vocab_size: int) -> list[list[float]]:
    """Build normalized log-probability rows from sparse per-frame probability dictionaries."""
    rows: list[list[float]] = []
    for probs in frame_probs:
        used = sum(probs.values())
        rem_slots = vocab_size - len(probs)
        floor = max(1e-6, (1.0 - used) / max(1, rem_slots))
        row = [floor] * vocab_size
        for idx, p in probs.items():
            row[idx] = p
        total = sum(row)
        rows.append([math.log(p / total) for p in row])
    return rows


class SanitizePhrasesTests(unittest.TestCase):
    def test_enforces_64_item_and_40_char_bounds_and_strips_controls(self):
        raw = [
            "  Kottayam\r\nVillage\x00\x07  ",
            "kottayam village",  # case-insensitive duplicate
            "\x01\x02\t\n",  # becomes empty
            "A" * 120,  # exceeds 40 chars
            "कोट्टयम\u200dस्पेशल",  # Indic script with ZWJ preserved
        ] + [f"item-{i}" for i in range(100)]

        cleaned = sanitize_phrases(raw)
        self.assertEqual(len(cleaned), MAX_PHRASES)
        self.assertEqual(cleaned[0], "Kottayam Village")
        self.assertEqual(cleaned[1], "A" * MAX_PHRASE_CHARS)
        self.assertEqual(cleaned[2], "कोट्टयम\u200dस्पेशल")
        for p in cleaned:
            self.assertLessEqual(len(p), MAX_PHRASE_CHARS)
            self.assertNotIn("\n", p)
            self.assertNotIn("\r", p)
            self.assertNotIn("\x00", p)

    def test_rejects_none_and_bare_string(self):
        self.assertEqual(sanitize_phrases(None), [])
        self.assertEqual(sanitize_phrases([]), [])
        self.assertEqual(sanitize_phrases("not-a-list"), [])  # type: ignore[arg-type]

    def test_parse_phrases_field_json_and_newline(self):
        self.assertEqual(parse_phrases_field('["Kottayam", "Masala Dosa"]'), ["Kottayam", "Masala Dosa"])
        self.assertEqual(parse_phrases_field(b"Kottayam\nMasala Dosa\r\nKottayam\n"), ["Kottayam", "Masala Dosa"])
        self.assertEqual(parse_phrases_field("Kottayam, Masala Dosa", allow_comma=True), ["Kottayam", "Masala Dosa"])
        self.assertEqual(parse_phrases_field(""), [])

    def test_beta_clamping(self):
        self.assertEqual(clamp_beta(-2.0), 0.0)
        self.assertEqual(clamp_beta(1.5), DEFAULT_BETA)
        self.assertEqual(clamp_beta(99.0), MAX_BETA)
        self.assertEqual(clamp_beta(float("nan")), 0.0)


class HotwordWFSTAndBeamSearchTests(unittest.TestCase):
    def test_rescues_ambiguous_regional_village_name_sentencepiece_vocab(self):
        # Vocab (SentencePiece style): blank=0, pieces 1..8
        vocab = ["<blk>", "▁ko", "tt", "ayam", "▁co", "ta", "▁book", "▁bus", "▁to"]
        # Utterance: "book to kottayam", where "kottayam" frames are acoustically ambiguous ("co"/"ta" slightly higher).
        lp = _make_log_probs(
            [
                {6: 0.90},  # ▁book
                {0: 0.85},  # blank
                {8: 0.90},  # ▁to
                {0: 0.85},  # blank
                {4: 0.50, 1: 0.35},  # ▁co (0.50) vs ▁ko (0.35)
                {5: 0.48, 2: 0.36},  # ta (0.48) vs tt (0.36)
                {3: 0.88},  # ayam
            ],
            len(vocab),
        )

        # Unbiased CTC beam search picks the acoustically higher mishearing "cotaayam".
        plain_text, _ = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4, wfst=None)
        self.assertEqual(plain_text, "book to cotaayam")

        # HotwordWFST rescues "kottayam".
        wfst = HotwordWFST(["Kottayam"], vocab=vocab, beta=1.5)
        biased_text, _ = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4, wfst=wfst, beta=1.5)
        self.assertEqual(biased_text, "book to kottayam")

    def test_rescues_ambiguous_indic_script_hotword(self):
        # Devanagari SentencePiece pieces (blank_id = len(vocab), IndicConformer layout)
        pieces = ["▁को", "ट्ट", "यम", "▁गो", "ट", "▁कल"]
        blank = len(pieces)
        # "कोट्टयम" vs mishearing "गोटयम"
        lp = _make_log_probs(
            [
                {5: 0.90},  # ▁कल
                {blank: 0.85},
                {3: 0.50, 0: 0.35},  # ▁गो vs ▁को
                {4: 0.50, 1: 0.35},  # ट vs ट्ट
                {2: 0.90},  # यम
            ],
            len(pieces) + 1,
        )
        plain_text, _ = ctc_prefix_beam_search(lp, pieces, blank_id=blank, beam_width=4)
        self.assertEqual(plain_text, "कल गोटयम")

        wfst = HotwordWFST(["कोट्टयम"], vocab=pieces, beta=1.5)
        biased_text, _ = ctc_prefix_beam_search(lp, pieces, blank_id=blank, beam_width=4, wfst=wfst)
        self.assertEqual(biased_text, "कल कोट्टयम")

    def test_rescues_character_level_vocab_hotword(self):
        # Character-level vocabulary: blank=0
        vocab = ["<blk>", " ", "i", "d", "u", "k", "t", "o", "a"]
        # Target hotword "idukki" (note double 'k' across blank!).
        # Frame 2 ('d' vs 't') and frame 4 ('u' vs 'o') are slightly ambiguous.
        lp = _make_log_probs(
            [
                {2: 0.85},          # i
                {6: 0.48, 3: 0.38}, # t vs d
                {7: 0.48, 4: 0.38}, # o vs u
                {5: 0.85},          # k
                {0: 0.85},          # blank (separating double k)
                {5: 0.85},          # k
                {2: 0.85},          # i
            ],
            len(vocab),
        )
        plain_text, _ = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4)
        self.assertEqual(plain_text, "itokki")

        wfst = HotwordWFST(["idukki"], vocab=vocab, beta=1.5)
        biased_text, _ = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4, wfst=wfst)
        self.assertEqual(biased_text, "idukki")

    def test_unrelated_utterances_and_shared_prefixes_are_not_corrupted(self):
        vocab = ["<blk>", "▁ko", "tt", "ayam", "ta", "▁ram", "bo", "▁tea", "▁milk"]
        wfst = HotwordWFST(["Kottayam", "ram"], vocab=vocab, beta=1.5)

        # 1. Exact WFST score cancellation on shared-prefix mismatch ("kota" vs "kottayam") and superstring ("rambo" vs "ram").
        self.assertAlmostEqual(wfst.score_sequence(["▁ko", "ta"]), 0.0, places=9)
        self.assertAlmostEqual(wfst.score_sequence(["▁ram", "bo"]), 0.0, places=9)
        self.assertAlmostEqual(wfst.score_sequence(["▁ko", "tt"]), 0.0, places=9)  # incomplete prefix finalized to 0
        self.assertAlmostEqual(wfst.score_sequence(["▁tea", "▁milk"]), 0.0, places=9)
        self.assertGreater(wfst.score_sequence(["▁ko", "tt", "ayam"]), 0.0)
        self.assertGreater(wfst.score_sequence(["▁ram", "▁tea"]), 0.0)

        # 2. Clearly spoken "kota" is NOT corrupted into "kottayam" during beam search.
        lp_kota = _make_log_probs(
            [
                {1: 0.92},  # ▁ko
                {4: 0.92, 2: 0.02},  # ta clearly wins over tt
            ],
            len(vocab),
        )
        text_kota, _ = ctc_prefix_beam_search(lp_kota, vocab, blank_id=0, beam_width=4, wfst=wfst)
        self.assertEqual(text_kota, "kota")

        # 3. Clearly spoken unrelated utterance "tea milk" is untouched.
        lp_tea = _make_log_probs([{7: 0.93}, {0: 0.90}, {8: 0.93}], len(vocab))
        text_tea, _ = ctc_prefix_beam_search(lp_tea, vocab, blank_id=0, beam_width=4, wfst=wfst)
        self.assertEqual(text_tea, "tea milk")

    def test_multiword_phrase_and_subphrase_commit(self):
        wfst = HotwordWFST(["kottayam", "kottayam depot", "bus"], beta=1.5)
        # "kottayam" is committed even when followed by "bus" (not "depot"), and "bus" also matches!
        score_both = wfst.score_sequence(["▁kottayam", "▁bus"])
        score_kottayam = wfst.score_sequence(["▁kottayam"])
        score_bus = wfst.score_sequence(["▁bus"])
        self.assertAlmostEqual(score_both, score_kottayam + score_bus, places=9)

    def test_ctc_repeat_collapse_and_blank_separation(self):
        vocab = ["<blk>", "a", "b"]
        lp = _make_log_probs([{1: 0.9}, {1: 0.9}, {0: 0.9}, {1: 0.9}, {2: 0.9}], len(vocab))
        text, _ = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4)
        self.assertEqual(text, "aab")

    def test_beta_zero_matches_unbiased(self):
        vocab = ["<blk>", "▁ko", "tt", "ayam", "▁co", "ta"]
        lp = _make_log_probs([{4: 0.55, 1: 0.35}, {5: 0.55, 2: 0.35}, {3: 0.90}], len(vocab))
        wfst = HotwordWFST(["kottayam"], vocab=vocab, beta=1.5)
        t_plain, s_plain = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4)
        t_zero, s_zero = ctc_prefix_beam_search(lp, vocab, blank_id=0, beam_width=4, wfst=wfst, beta=0.0)
        self.assertEqual(t_zero, t_plain)
        self.assertAlmostEqual(s_zero, s_plain, places=9)


class WhisperPromptAndGBNFTests(unittest.TestCase):
    def test_format_whisper_prompt_bounded_and_clean(self):
        self.assertEqual(format_whisper_prompt([]), "")
        self.assertEqual(format_whisper_prompt(None), "")
        prompt = format_whisper_prompt(["Kottayam\n", "kottayam", "Masala Dosa\x00", "Haircut"])
        self.assertEqual(prompt, "Kottayam, Masala Dosa, Haircut")

        # Enforces max_prompt_chars cleanly on phrase boundaries
        many = [f"shop-item-{i:02d}" for i in range(64)]
        bounded = format_whisper_prompt(many, max_prompt_chars=50)
        self.assertLessEqual(len(bounded), 50)
        self.assertTrue(bounded.startswith("shop-item-00"))
        self.assertFalse(bounded.endswith(","))

    def test_build_whisper_gbnf_valid_and_escaped(self):
        self.assertEqual(build_whisper_gbnf([]), "")
        gbnf = build_whisper_gbnf(['6" pipe', "C:\\part", "Masala Dosa"])
        self.assertIn("root ::=", gbnf)
        self.assertIn("phrase ::=", gbnf)
        self.assertIn('"6\\" pipe"', gbnf)
        self.assertIn('"C:\\\\part"', gbnf)
        self.assertIn('"Masala Dosa"', gbnf)


@unittest.skipIf(np is None, "numpy not installed")
class NumpyAndServiceIntegrationTests(unittest.TestCase):
    def test_whisper_cmd_only_adds_prompt_when_phrases_non_empty(self):
        from geometer_speech.whisper_cpp import build_whisper_cmd

        plain = build_whisper_cmd("whisper-cli", "/m/en.bin", "/tmp/a.wav", "/tmp/a", 4)
        self.assertNotIn("--prompt", plain)
        empty = build_whisper_cmd("whisper-cli", "/m/en.bin", "/tmp/a.wav", "/tmp/a", 4, phrases=["  \n "])
        self.assertEqual(empty, plain)
        with_phrases = build_whisper_cmd("whisper-cli", "/m/en.bin", "/tmp/a.wav", "/tmp/a", 4, phrases=["Kottayam", "Haircut"])
        idx = with_phrases.index("--prompt")
        self.assertEqual(with_phrases[idx + 1], "Kottayam, Haircut")

    def test_indic_conformer_decode_uses_wfst_when_phrases_provided(self):
        from geometer_speech.indic import IndicConformer

        m = object.__new__(IndicConformer)
        m._vocab = {"hi": ["▁को", "ट्ट", "यम", "▁गो", "ट"], "ml": ["▁എ"], "kn": ["▁ಅ"]}
        m._masks = {"hi": np.array([0, 1, 2, 3, 4, 5]), "ml": np.array([6, 5]), "kn": np.array([7, 5])}
        m.languages = ("hi", "ml", "kn")

        # Ambiguous between "गोटयम" (slightly higher) and "कोट्टयम" (shop hotword).
        raw_hi = _make_log_probs([{3: 0.50, 0: 0.35}, {4: 0.50, 1: 0.35}, {2: 0.90}], 6)
        lp = np.full((3, 8), -10.0)
        lp[:, :6] = np.array(raw_hi)

        plain_text, plain_conf, plain_score = m._decode(lp, "hi")
        self.assertEqual(plain_text, "गोटयम")
        self.assertIsNotNone(plain_conf)

        biased_text, biased_conf, biased_score = m._decode(lp, "hi", phrases=["कोट्टयम"])
        self.assertEqual(biased_text, "कोट्टयम")
        self.assertIsNotNone(biased_conf)
        self.assertGreaterEqual(biased_conf, 0.0)
        self.assertLessEqual(biased_conf, 1.0)
        self.assertAlmostEqual(biased_score, plain_score, places=6)

    @unittest.skipUnless(shutil.which("ffmpeg"), "ffmpeg not installed")
    def test_stt_handler_accepts_and_forwards_phrases(self):
        import io
        from dataclasses import replace

        from geometer_speech.config import Settings
        from geometer_speech.server import make_handler
        from geometer_speech.service import SpeechService

        try:
            from .fakes import FakeEngine, FakeGuesser, multipart_body, tone_wav
        except ImportError:
            from fakes import FakeEngine, FakeGuesser, multipart_body, tone_wav

        ffmpeg = shutil.which("ffmpeg") or "ffmpeg"
        indic = FakeEngine("fake-indic", ("hi", "ml", "kn"), "कोट्टयम")
        whisper = FakeEngine("fake-whisper", ("en",), "Kottayam")
        service = SpeechService(replace(Settings(), ffmpeg=ffmpeg), indic, whisper, FakeGuesser("hi", 0.9))
        handler_cls = make_handler(service)

        def invoke_handler(path: str, body: bytes, headers: dict[str, str]):
            h = object.__new__(handler_cls)
            h.path = path
            h.headers = {"Content-Length": str(len(body)), **headers}
            h.rfile = io.BytesIO(body)
            h.wfile = io.BytesIO()
            h._consumed = False
            h.close_connection = False
            sent: dict = {}

            def capture_send(status: int, payload: dict, retry_after=None):
                sent["status"] = status
                sent["body"] = payload

            h._send = capture_send  # type: ignore[method-assign]
            h.do_POST()
            return sent["status"], sent["body"]

        wav = tone_wav(1)

        # 1. Omitted phrases: engine receives None (backward compatible)
        body0, ctype0 = multipart_body(wav, "hi")
        st0, _ = invoke_handler("/stt", body0, {"Content-Type": ctype0})
        self.assertEqual(st0, 200)
        self.assertEqual(indic.phrase_calls[-1], None)

        # 2. Multipart JSON array `phrases`
        body1, ctype1 = multipart_body(wav, "hi", phrases=json.dumps(["कोट्टयम", "हेयरकट\n"]))
        st1, _ = invoke_handler("/stt", body1, {"Content-Type": ctype1})
        self.assertEqual(st1, 200)
        self.assertEqual(indic.phrase_calls[-1], ["कोट्टयम", "हेयरकट"])

        # 3. Multipart newline-separated `phrases`
        body2, ctype2 = multipart_body(wav, "en", phrases="Kottayam\nMasala Dosa\nKottayam")
        st2, _ = invoke_handler("/stt", body2, {"Content-Type": ctype2})
        self.assertEqual(st2, 200)
        self.assertEqual(whisper.phrase_calls[-1], ["Kottayam", "Masala Dosa"])

        # 4. Raw audio with `?phrases=` query param
        q = quote(json.dumps(["Idukki", "Munnar"]))
        st3, _ = invoke_handler(f"/stt?language=en&phrases={q}", wav, {"Content-Type": "audio/wav"})
        self.assertEqual(st3, 200)
        self.assertEqual(whisper.phrase_calls[-1], ["Idukki", "Munnar"])

        # 5. Raw audio with `X-Phrases` header
        st4, _ = invoke_handler("/stt?language=kn", wav, {"Content-Type": "audio/wav", "X-Phrases": "Mysuru, Mandya"})
        self.assertEqual(st4, 200)
        self.assertEqual(indic.phrase_calls[-1], ["Mysuru", "Mandya"])


if __name__ == "__main__":
    unittest.main()
