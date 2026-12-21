"""WFST / Hotword Prefix-Trie Contextual Biasing for Geometer voice notes (A4).

Why this module exists:
Small self-hosted speech models (IndicConformer 600M CTC ONNX and whisper.cpp small.en) often
mishear shop-specific regional names, dishes, services, or local village/town names when acoustic
log-probabilities are slightly ambiguous. Purely greedy CTC decoding cannot use domain context,
while naive per-character boosting without failure cancellation corrupts unrelated utterances
into hotwords.

This module implements:
1. `sanitize_phrases`: strict input bounding (max 64 phrases, max 40 chars each, control-char
   stripping, case-insensitive deduplication) so callers can never pass unbounded text or prompts.
2. `HotwordWFST`: a weighted prefix-trie (Weighted Finite-State Transducer) with potential pushing
   and failure-arc backtracking/cancellation. Matching a hotword prefix accumulates a bounded
   sublinear log-prob bonus controlled by `beta` (clamped to [0.0, 4.0]). If a prefix mismatches
   before completing a word, or ends incomplete at end-of-utterance, the failure arc cancels the
   unearned partial potential back to the last committed word-boundary match so unrelated words
   receive net weight 0.0 and are never distorted.
3. `ctc_prefix_beam_search`: exact CTC prefix beam search (default B=4) with log-sum-exp blank
   and non-blank merging and per-beam `HotwordWFST` shallow fusion. Works on both `numpy.ndarray`
   and pure-Python nested lists using only the Python standard library.
4. `format_whisper_prompt` and `build_whisper_gbnf`: bounded `--prompt` and GBNF command-vocabulary
   grammar builders for `whisper.cpp`.
"""
from __future__ import annotations

import json
import math
import unicodedata
from dataclasses import dataclass
from typing import Iterable, Sequence

MAX_PHRASES = 64
MAX_PHRASE_CHARS = 40
DEFAULT_BETA = 1.5
MIN_BETA = 0.0
MAX_BETA = 4.0
DEFAULT_WHISPER_PROMPT_CHARS = 800

_NEG_INF = -math.inf
_ROOT_STATE = 0
_NO_MATCH_STATE = -1


def clamp_beta(beta: float) -> float:
    """Clamp shallow-fusion weight `beta` to the safe bounded range [0.0, 4.0]."""
    val = float(beta)
    if math.isnan(val) or val < MIN_BETA:
        return MIN_BETA
    if val > MAX_BETA:
        return MAX_BETA
    return val


def sanitize_phrases(
    raw_phrases: Iterable[str] | None,
    max_phrases: int = MAX_PHRASES,
    max_chars: int = MAX_PHRASE_CHARS,
) -> list[str]:
    """Sanitize hotword phrases: strip control chars/newlines, deduplicate, cap count and length.

    Preserves Unicode scripts (Devanagari, Malayalam, Kannada, Latin) and Indic joiners (ZWJ/ZWNJ)
    while removing all Unicode control characters (category Cc). Never accepts arbitrary long inputs.
    """
    if raw_phrases is None or max_phrases <= 0 or max_chars <= 0:
        return []
    if isinstance(raw_phrases, (str, bytes)):
        return []

    out: list[str] = []
    seen: set[str] = set()
    for item in raw_phrases:
        if not isinstance(item, str):
            continue
        # Replace line breaks and tabs with spaces; drop all other Unicode control chars (Cc).
        chars: list[str] = []
        for ch in item:
            if ch in ("\r", "\n", "\t"):
                chars.append(" ")
            elif unicodedata.category(ch) == "Cc":
                continue
            else:
                chars.append(ch)
        cleaned = " ".join("".join(chars).split())
        if not cleaned:
            continue
        if len(cleaned) > max_chars:
            cleaned = cleaned[:max_chars].strip()
        if not cleaned:
            continue
        key = cleaned.casefold()
        if key in seen:
            continue
        seen.add(key)
        out.append(cleaned)
        if len(out) >= max_phrases:
            break
    return out


def parse_phrases_field(raw: str | bytes | None, *, allow_comma: bool = False) -> list[str]:
    """Parse a `phrases` HTTP field (JSON array of strings, or newline-separated text)."""
    if raw is None:
        return []
    if isinstance(raw, bytes):
        text = raw.decode("utf-8", "replace")
    else:
        text = str(raw)
    stripped = text.strip()
    if not stripped:
        return []
    if stripped.startswith("["):
        try:
            parsed = json.loads(stripped)
            if isinstance(parsed, list):
                return sanitize_phrases([x for x in parsed if isinstance(x, str)])
        except (ValueError, TypeError):
            pass
    if allow_comma and "\n" not in stripped and "\r" not in stripped:
        parts = stripped.split(",")
    else:
        parts = stripped.splitlines()
    return sanitize_phrases(parts)


def _log_add_exp(a: float, b: float) -> float:
    """Numerically stable log(exp(a) + exp(b)) handling -inf."""
    if a == _NEG_INF:
        return b
    if b == _NEG_INF:
        return a
    if a < b:
        a, b = b, a
    return a + math.log1p(math.exp(b - a))


@dataclass
class _TrieNode:
    children: dict[str, int]
    depth: int
    unit_potential: float
    is_terminal: bool = False
    # Unit potential of the nearest word-boundary-valid terminal ancestor along this path.
    committed_base: float = 0.0
    # True when this node was reached via a space (' ') inside a multi-word phrase.
    after_space: bool = False


class HotwordWFST:
    """Weighted character/piece prefix-trie (WFST) with failure-arc weight cancellation.

    Supports both SentencePiece/subword piece vocabularies (where '▁' marks a word boundary) and
    character-level vocabularies. Each matching character advances along the trie with sublinear
    potential `unit_phi(d) = log(1 + d)` scaled by `beta` (clamped to [0.0, 4.0]).

    Failure backtracking guarantees zero net distortion on unrelated words:
    - Any partial prefix that mismatches before a word boundary refunds its unearned potential
      (`-(phi(u) - committed_base)`) and enters a non-matching mid-word sink until the next space,
      or retries from root if the mismatch happened immediately after a space.
    - At end of utterance, `finalize(state)` refunds any uncommitted partial prefix potential.
    """

    def __init__(
        self,
        phrases: Iterable[str],
        vocab: Sequence[str] | None = None,
        beta: float = DEFAULT_BETA,
    ) -> None:
        self.phrases: list[str] = sanitize_phrases(phrases)
        self.beta: float = clamp_beta(beta)
        self._nodes: list[_TrieNode] = [
            _TrieNode(children={}, depth=0, unit_potential=0.0, is_terminal=False, committed_base=0.0, after_space=True)
        ]
        self._build_trie()

        self._vocab: tuple[str, ...] = tuple(vocab) if vocab is not None else ()
        # Precomputed per-(state, piece_text) transitions (unit weight, scaled by beta on use).
        self._text_cache: dict[tuple[int, str], tuple[int, float]] = {}
        # Per-state set of vocab token IDs that make positive progress (used to keep hotword pieces
        # in the candidate set even for large vocabularies).
        self._active_tokens: dict[int, tuple[int, ...]] = {}
        if self._vocab and self.phrases:
            self._index_vocab()

    @property
    def empty(self) -> bool:
        return not self.phrases

    def _build_trie(self) -> None:
        for phrase in self.phrases:
            norm = phrase.lower()
            node_id = _ROOT_STATE
            for ch in norm:
                node = self._nodes[node_id]
                nxt = node.children.get(ch)
                if nxt is None:
                    nxt = len(self._nodes)
                    new_depth = node.depth + (0 if ch == " " else 1)
                    self._nodes.append(
                        _TrieNode(
                            children={},
                            depth=new_depth,
                            unit_potential=math.log1p(new_depth),
                            is_terminal=False,
                            committed_base=0.0,
                            after_space=(ch == " "),
                        )
                    )
                    node.children[ch] = nxt
                node_id = nxt
            self._nodes[node_id].is_terminal = True

        # Propagate committed_base down multi-word branches (DFS from root).
        # A terminal node's potential becomes committed_base for its space (' ') subtree, because
        # once a space follows a terminal phrase, that shorter phrase is a complete word match.
        stack: list[tuple[int, float]] = [(_ROOT_STATE, 0.0)]
        while stack:
            nid, base = stack.pop()
            node = self._nodes[nid]
            node.committed_base = base
            for ch, child_id in node.children.items():
                if ch == " " and node.is_terminal:
                    child_base = node.unit_potential
                else:
                    child_base = base
                stack.append((child_id, child_base))

    def _index_vocab(self) -> None:
        """Index vocab token IDs by their normalized leading character for fast beam candidate lookup."""
        first_char_to_ids: dict[str, list[int]] = {}
        boundary_first_char_to_ids: dict[str, list[int]] = {}
        space_only_ids: list[int] = []

        for idx, piece in enumerate(self._vocab):
            if not piece:
                continue
            norm = piece.replace("▁", " ").lower()
            if not norm:
                continue
            if norm.startswith(" "):
                rest = norm.lstrip(" ")
                if not rest:
                    space_only_ids.append(idx)
                else:
                    boundary_first_char_to_ids.setdefault(rest[0], []).append(idx)
            else:
                first_char_to_ids.setdefault(norm[0], []).append(idx)

        root_children = self._nodes[_ROOT_STATE].children
        root_active: list[int] = []
        for ch in root_children:
            root_active.extend(first_char_to_ids.get(ch, ()))
            root_active.extend(boundary_first_char_to_ids.get(ch, ()))
        self._active_tokens[_ROOT_STATE] = tuple(dict.fromkeys(root_active))

        # From _NO_MATCH_STATE, only space-prefixed tokens can return to root and begin a hotword.
        no_match_active: list[int] = list(space_only_ids)
        for ch in root_children:
            no_match_active.extend(boundary_first_char_to_ids.get(ch, ()))
        self._active_tokens[_NO_MATCH_STATE] = tuple(dict.fromkeys(no_match_active))

        for state_id in range(1, len(self._nodes)):
            node = self._nodes[state_id]
            active: list[int] = []
            for ch in node.children:
                if ch == " ":
                    active.extend(space_only_ids)
                    space_child = self._nodes[node.children[" "]]
                    for nxt_ch in space_child.children:
                        active.extend(boundary_first_char_to_ids.get(nxt_ch, ()))
                else:
                    active.extend(first_char_to_ids.get(ch, ()))
            if node.is_terminal:
                # A space-prefixed token can commit this terminal phrase and start another hotword.
                active.extend(space_only_ids)
                for ch in root_children:
                    active.extend(boundary_first_char_to_ids.get(ch, ()))
            self._active_tokens[state_id] = tuple(dict.fromkeys(active))

    def active_token_ids(self, state: int) -> tuple[int, ...]:
        """Vocab token IDs that can advance or start a hotword from `state`."""
        return self._active_tokens.get(state, ())

    def _step_char_unit(self, state: int, ch: str) -> tuple[int, float]:
        """Advance one lowercased character; returns (next_state, unit_weight_delta)."""
        if state == _NO_MATCH_STATE:
            if ch == " ":
                return _ROOT_STATE, 0.0
            return _NO_MATCH_STATE, 0.0

        node = self._nodes[state]
        if state == _ROOT_STATE:
            if ch == " ":
                return _ROOT_STATE, 0.0
            nxt = node.children.get(ch)
            if nxt is not None:
                return nxt, self._nodes[nxt].unit_potential
            return _NO_MATCH_STATE, 0.0

        # Inside the trie (state > 0).
        nxt = node.children.get(ch)
        if nxt is not None:
            return nxt, self._nodes[nxt].unit_potential - node.unit_potential

        # Mismatch or word boundary completion.
        if ch == " ":
            if node.is_terminal:
                # Complete word match! Commit its full potential and return to root.
                return _ROOT_STATE, 0.0
            # Incomplete prefix ended at space: cancel unearned partial potential and return to root.
            return _ROOT_STATE, -(node.unit_potential - node.committed_base)

        # Non-space character did not match any child edge.
        refund = -(node.unit_potential - node.committed_base)
        if node.after_space:
            # We were at a word boundary inside a multi-word phrase (e.g. after "kottayam ");
            # refund anything uncommitted and try starting a fresh hotword from root with `ch`.
            nxt_from_root = self._nodes[_ROOT_STATE].children.get(ch)
            if nxt_from_root is not None:
                return nxt_from_root, refund + self._nodes[nxt_from_root].unit_potential
            return _NO_MATCH_STATE, refund
        return _NO_MATCH_STATE, refund

    def _step_text_unit(self, state: int, text: str) -> tuple[int, float]:
        """Advance a piece string (converting SentencePiece '▁' to space); returns (next_state, unit_delta)."""
        if self.empty or not text:
            return state, 0.0
        norm = text.replace("▁", " ").lower()
        cur = state
        total = 0.0
        for ch in norm:
            cur, delta = self._step_char_unit(cur, ch)
            total += delta
        return cur, total

    def step_text(self, state: int, text: str, beta: float | None = None) -> tuple[int, float]:
        """Advance a piece or substring from `state`; returns (next_state, weighted_bonus_delta)."""
        eff_beta = self.beta if beta is None else clamp_beta(beta)
        if eff_beta == 0.0 or self.empty or not text:
            return state, 0.0
        nxt, unit_delta = self._step_text_unit(state, text)
        return nxt, unit_delta * eff_beta

    def step_token_id(self, state: int, token_id: int, piece: str | None = None, beta: float | None = None) -> tuple[int, float]:
        """Advance a vocabulary token ID with per-(state, piece_text) memoization."""
        eff_beta = self.beta if beta is None else clamp_beta(beta)
        if eff_beta == 0.0 or self.empty:
            return state, 0.0
        tok_text = piece if piece is not None else (self._vocab[token_id] if 0 <= token_id < len(self._vocab) else "")
        key = (state, tok_text)
        cached = self._text_cache.get(key)
        if cached is None:
            cached = self._step_text_unit(state, tok_text)
            self._text_cache[key] = cached
        nxt, unit_delta = cached
        return nxt, unit_delta * eff_beta

    def finalize(self, state: int, beta: float | None = None) -> float:
        """End-of-utterance weight adjustment: refunds any incomplete prefix potential."""
        eff_beta = self.beta if beta is None else clamp_beta(beta)
        if eff_beta == 0.0 or self.empty or state <= _ROOT_STATE:
            return 0.0
        node = self._nodes[state]
        if node.is_terminal:
            return 0.0
        return -(node.unit_potential - node.committed_base) * eff_beta

    def score_sequence(self, pieces: Sequence[str], beta: float | None = None) -> float:
        """Compute total WFST biasing score for a complete sequence of pieces (useful for diagnostics/tests)."""
        state = _ROOT_STATE
        total = 0.0
        for p in pieces:
            state, delta = self.step_text(state, p, beta=beta)
            total += delta
        total += self.finalize(state, beta=beta)
        return total


def _as_frame_rows(log_probs) -> list[Sequence[float]]:
    """Accept either a 2D numpy.ndarray or pure-Python list[list[float]] without requiring numpy."""
    if hasattr(log_probs, "tolist"):
        rows = log_probs.tolist()
    else:
        rows = list(log_probs)
    if not rows:
        return []
    # Allow a 3D batch-1 tensor [1, T, V] defensively.
    if isinstance(rows[0], (list, tuple)) and rows[0] and isinstance(rows[0][0], (list, tuple)):
        rows = rows[0]
    return rows


def _piece_lookup(vocab: Sequence[str], vocab_size: int, blank_id: int):
    """Map column index k (k != blank_id) to piece text, supporting both len(vocab)==V and len(vocab)==V-1."""
    n = len(vocab)
    if n == vocab_size:
        return lambda k: vocab[k]
    if n == vocab_size - 1:
        if blank_id == vocab_size - 1:
            return lambda k: vocab[k]
        return lambda k: vocab[k if k < blank_id else k - 1]
    raise ValueError(f"vocab length {n} does not match log_probs width {vocab_size} (blank_id={blank_id})")


def ctc_prefix_beam_search(
    log_probs,
    vocab: Sequence[str],
    blank_id: int = 0,
    beam_width: int = 4,
    wfst: HotwordWFST | None = None,
    beta: float | None = None,
) -> tuple[str, float]:
    """CTC prefix beam search (default B=4) with exact log-sum-exp merging and optional HotwordWFST fusion.

    Args:
        log_probs: 2D array-like `[T, V]` of frame log-probabilities (numpy.ndarray or Python lists).
        vocab: Token piece strings. Accepts either length `V` (including a placeholder at `blank_id`)
            or length `V - 1` (non-blank pieces only, e.g., IndicConformer where `blank_id == len(vocab)`).
        blank_id: Column index of the CTC blank symbol.
        beam_width: Number of prefix hypotheses kept after each frame (default 4).
        wfst: Optional `HotwordWFST` for contextual biasing.
        beta: Optional shallow-fusion weight override (clamped to [0.0, 4.0]). When omitted, uses
            `wfst.beta` if `wfst` is given, else `DEFAULT_BETA` (1.5).

    Returns:
        `(decoded_text, total_score)` for the highest-scoring beam after end-of-utterance finalization.
    """
    rows = _as_frame_rows(log_probs)
    if not rows:
        return "", 0.0

    vocab_size = len(rows[0])
    if vocab_size == 0:
        return "", 0.0
    if not (0 <= blank_id < vocab_size):
        raise ValueError(f"blank_id {blank_id} out of range for vocab_size {vocab_size}")
    width = max(1, int(beam_width))
    piece_of = _piece_lookup(vocab, vocab_size, blank_id)

    use_wfst = wfst is not None and not wfst.empty
    eff_beta = 0.0
    if use_wfst:
        assert wfst is not None
        eff_beta = wfst.beta if beta is None else clamp_beta(beta)
        if eff_beta == 0.0:
            use_wfst = False

    # Map from column index to vocab index for active_token_ids when wfst was built on `vocab`.
    wfst_vocab_matches_cols = use_wfst and wfst is not None and len(wfst._vocab) == len(vocab)
    # Candidate top-k cap per frame so large vocabularies stay fast while never missing hotword pieces.
    top_k = min(vocab_size, max(width * 4, 16))

    # Beams map: prefix tuple[int, ...] -> [p_b, p_nb, wfst_state, wfst_score]
    beams: dict[tuple[int, ...], list] = {(): [0.0, _NEG_INF, _ROOT_STATE, 0.0]}

    for frame in rows:
        # Select candidate token indices for this frame: top-k acoustically + blank + WFST active tokens.
        if vocab_size <= top_k:
            base_candidates = list(range(vocab_size))
        else:
            indexed = sorted(range(vocab_size), key=frame.__getitem__, reverse=True)[:top_k]
            cand_set = set(indexed)
            cand_set.add(blank_id)
            if use_wfst and wfst is not None and wfst_vocab_matches_cols:
                offset_needed = len(vocab) == vocab_size - 1 and blank_id < vocab_size - 1
                for entry in beams.values():
                    for v_idx in wfst.active_token_ids(entry[2]):
                        col = v_idx if not offset_needed else (v_idx if v_idx < blank_id else v_idx + 1)
                        if 0 <= col < vocab_size:
                            cand_set.add(col)
            base_candidates = sorted(cand_set)

        next_beams: dict[tuple[int, ...], list] = {}
        blank_lp = float(frame[blank_id])

        for prefix, (p_b, p_nb, state, w_score) in beams.items():
            p_total = _log_add_exp(p_b, p_nb)

            # 1. Emit blank -> stays on `prefix`.
            cur = next_beams.get(prefix)
            if cur is None:
                next_beams[prefix] = [p_total + blank_lp, _NEG_INF, state, w_score]
            else:
                cur[0] = _log_add_exp(cur[0], p_total + blank_lp)

            last = prefix[-1] if prefix else -1

            # 2. Emit non-blank token k.
            for k in base_candidates:
                if k == blank_id:
                    continue
                lp = float(frame[k])
                if k == last:
                    # 2a. Repeat collapse from non-blank alignment -> stays on `prefix`.
                    if p_nb > _NEG_INF:
                        cur = next_beams.get(prefix)
                        if cur is None:
                            next_beams[prefix] = [_NEG_INF, p_nb + lp, state, w_score]
                        else:
                            cur[1] = _log_add_exp(cur[1], p_nb + lp)
                    # 2b. Repeat separated by blank -> extends to `prefix + (k,)`.
                    if p_b > _NEG_INF:
                        new_prefix = prefix + (k,)
                        nxt = next_beams.get(new_prefix)
                        if nxt is None:
                            if use_wfst and wfst is not None:
                                nxt_state, delta_w = wfst.step_token_id(state, k, piece=piece_of(k), beta=eff_beta)
                                next_beams[new_prefix] = [_NEG_INF, p_b + lp, nxt_state, w_score + delta_w]
                            else:
                                next_beams[new_prefix] = [_NEG_INF, p_b + lp, _ROOT_STATE, 0.0]
                        else:
                            nxt[1] = _log_add_exp(nxt[1], p_b + lp)
                else:
                    # 2c. Distinct token -> extends to `prefix + (k,)` from both blank & non-blank.
                    new_prefix = prefix + (k,)
                    nxt = next_beams.get(new_prefix)
                    if nxt is None:
                        if use_wfst and wfst is not None:
                            nxt_state, delta_w = wfst.step_token_id(state, k, piece=piece_of(k), beta=eff_beta)
                            next_beams[new_prefix] = [_NEG_INF, p_total + lp, nxt_state, w_score + delta_w]
                        else:
                            next_beams[new_prefix] = [_NEG_INF, p_total + lp, _ROOT_STATE, 0.0]
                    else:
                        nxt[1] = _log_add_exp(nxt[1], p_total + lp)

        # Keep top `beam_width` prefixes by combined acoustic + WFST score.
        ranked = sorted(
            next_beams.items(),
            key=lambda kv: _log_add_exp(kv[1][0], kv[1][1]) + kv[1][3],
            reverse=True,
        )[:width]
        beams = dict(ranked)

    # Finalize: apply end-of-utterance WFST cancellation for incomplete prefixes and pick winner.
    best_prefix: tuple[int, ...] = ()
    best_score = _NEG_INF
    for prefix, (p_b, p_nb, state, w_score) in beams.items():
        acoustic = _log_add_exp(p_b, p_nb)
        final_adj = wfst.finalize(state, beta=eff_beta) if (use_wfst and wfst is not None) else 0.0
        total = acoustic + w_score + final_adj
        if total > best_score:
            best_score = total
            best_prefix = prefix

    text = "".join(piece_of(k) for k in best_prefix).replace("▁", " ").strip()
    text = " ".join(text.split())
    return text, best_score


def format_whisper_prompt(
    phrases: Iterable[str] | None,
    max_prompt_chars: int = DEFAULT_WHISPER_PROMPT_CHARS,
) -> str:
    """Build a bounded `--prompt` string for whisper.cpp from sanitized shop phrases."""
    cleaned = sanitize_phrases(phrases)
    if not cleaned or max_prompt_chars <= 0:
        return ""
    parts: list[str] = []
    used = 0
    for phrase in cleaned:
        sep_len = 2 if parts else 0
        if used + sep_len + len(phrase) > max_prompt_chars:
            break
        parts.append(phrase)
        used += sep_len + len(phrase)
    return ", ".join(parts)


def _escape_gbnf_literal(text: str) -> str:
    """Escape a string literal for GBNF double-quoted terminals."""
    return text.replace("\\", "\\\\").replace('"', '\\"')


def build_whisper_gbnf(phrases: Iterable[str] | None) -> str:
    """Build a bounded GBNF command-vocabulary grammar for whisper.cpp `--grammar`."""
    cleaned = sanitize_phrases(phrases)
    if not cleaned:
        return ""
    alts = " | ".join(f'"{_escape_gbnf_literal(p)}"' for p in cleaned)
    return "\n".join(
        [
            "root ::= ws? phrase (sep phrase)* ws?",
            f"phrase ::= {alts}",
            "sep ::= [ ,.]+",
            "ws ::= [ \\t]*",
            "",
        ]
    )
