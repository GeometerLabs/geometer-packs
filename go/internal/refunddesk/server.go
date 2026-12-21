package refunddesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HTTPBillingClient connects Desk to a billing/helpdesk HTTP API (or geo-guard
// sitting in front of one, or a local stand-in billing server).
type HTTPBillingClient struct {
	BaseURL string
	Token   string
	Client  *http.Client
}

// NewHTTPBillingClient creates a client with a bounded timeout.
func NewHTTPBillingClient(baseURL, token string, timeout time.Duration) *HTTPBillingClient {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &HTTPBillingClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   strings.TrimSpace(token),
		Client:  &http.Client{Timeout: timeout},
	}
}

func (c *HTTPBillingClient) LookupOrder(ctx context.Context, orderID, ticketID string) (UpstreamOrderState, error) {
	u := fmt.Sprintf("%s/v1/orders/%s?ticket_id=%s", c.BaseURL, url.PathEscape(orderID), url.QueryEscape(ticketID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return UpstreamOrderState{}, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return UpstreamOrderState{}, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return UpstreamOrderState{}, fmt.Errorf("%w: %v", ErrUpstreamUnavailable, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return UpstreamOrderState{}, fmt.Errorf("%w: %s", ErrOrderNotFound, orderID)
	}
	if resp.StatusCode != http.StatusOK {
		return UpstreamOrderState{}, fmt.Errorf("%w: status %d (%s)", ErrUpstreamUnavailable, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var st UpstreamOrderState
	if err := json.Unmarshal(body, &st); err != nil {
		return UpstreamOrderState{}, fmt.Errorf("%w: invalid json: %v", ErrUpstreamUnavailable, err)
	}
	if st.OrderID == "" {
		st.OrderID = orderID
	}
	return st, nil
}

func (c *HTTPBillingClient) ExecutePayout(ctx context.Context, preq PayoutRequest) (PayoutReceipt, error) {
	path := "/v1/refunds"
	if preq.Action == ActionCredit {
		path = "/v1/credits"
	}
	payload := map[string]any{
		"order_id":     preq.OrderID,
		"ticket_id":    preq.TicketID,
		"amount":       preq.AmountMinor,
		"amount_minor": preq.AmountMinor,
		"currency":     preq.Currency,
		"reason":       preq.Reason,
		"policy_hash":  preq.PolicyHash,
	}
	if preq.ApprovalID != "" {
		payload["approval_id"] = preq.ApprovalID
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return PayoutReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", preq.IdempotencyKey)
	if preq.RequestedBy != "" {
		req.Header.Set("Geo-Requested-By", preq.RequestedBy)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.Client.Do(req)
	if err != nil {
		// Network drop / timeout after sending: outcome is unknown -> hold for reconciliation.
		return PayoutReceipt{}, fmt.Errorf("%w: %v", ErrLostAcknowledgement, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return PayoutReceipt{}, fmt.Errorf("%w: %v", ErrLostAcknowledgement, err)
	}

	if resp.StatusCode == http.StatusGatewayTimeout || resp.StatusCode >= 500 {
		return PayoutReceipt{}, fmt.Errorf("%w: gateway status %d", ErrLostAcknowledgement, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusAccepted {
		return PayoutReceipt{}, fmt.Errorf("%w: held by guard (202)", ErrApprovalRequired)
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return PayoutReceipt{}, fmt.Errorf("%w: status %d (%s)", ErrUpstreamRejected, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed struct {
		UpstreamRef string `json:"upstream_ref"`
		ID          string `json:"id"`
		RefundID    string `json:"refund_id"`
		CreditID    string `json:"credit_id"`
		Status      string `json:"status"`
	}
	_ = json.Unmarshal(body, &parsed)
	ref := parsed.UpstreamRef
	if ref == "" {
		ref = parsed.RefundID
	}
	if ref == "" {
		ref = parsed.CreditID
	}
	if ref == "" {
		ref = parsed.ID
	}
	return PayoutReceipt{
		UpstreamRef: ref,
		Status:      parsed.Status,
	}, nil
}

// NewHandler builds the HTTP API handler for Desk:
//   - GET  /health, /readyz, /healthz
//   - GET  /policies, POST /policies
//   - POST /evaluate
//   - POST /approvals/request
//   - POST /approve
//   - POST /execute
//   - POST /reconcile
//   - GET  /dossier/{ticketId}
func NewHandler(desk *Desk) http.Handler {
	mux := http.NewServeMux()

	healthHandler := func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		policies, err := desk.Policies.ListPolicies()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "store_error", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                  true,
			"service":             "refund-desk",
			"company_name":        desk.Config.CompanyName,
			"live_money_movement": desk.Config.LiveMoneyMovement,
			"policies_loaded":     len(policies),
		})
	}
	mux.HandleFunc("/health", healthHandler)
	mux.HandleFunc("/readyz", healthHandler)
	mux.HandleFunc("/healthz", healthHandler)

	mux.HandleFunc("/policies", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := desk.Policies.ListPolicies()
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "store_error", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"policies": list})
		case http.MethodPost:
			var p Policy
			if err := decodeJSON(r.Body, &p); err != nil {
				writeJSONError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			sealed, err := desk.Policies.UpsertPolicy(p)
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_policy", err.Error())
				return
			}
			writeJSON(w, http.StatusCreated, sealed)
		default:
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or POST")
		}
	})

	mux.HandleFunc("/evaluate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var req TicketRequest
		if err := decodeJSON(r.Body, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		ev, err := desk.Evaluate(r.Context(), req)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_ticket", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ev)
	})

	mux.HandleFunc("/approvals/request", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var req ApprovalRequest
		if err := decodeJSON(r.Body, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		rec, err := desk.RequestApproval(r.Context(), req)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid_approval_request", err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	})

	mux.HandleFunc("/approve", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var body struct {
			ApprovalID  string `json:"approval_id"`
			ReviewerID  string `json:"reviewer_id"`
			Decision    string `json:"decision"`
			Note        string `json:"note"`
			TicketID    string `json:"ticket_id"`
			OrderID     string `json:"order_id"`
			Action      string `json:"action"`
			AmountMinor int64  `json:"amount_minor"`
			Currency    string `json:"currency"`
			PolicyHash  string `json:"policy_hash"`
			RequestedBy string `json:"requested_by"`
		}
		if err := decodeJSON(r.Body, &body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if strings.TrimSpace(body.Decision) == "" {
			body.Decision = ApprovalApproved
		}

		// If caller supplied no approval_id and no reviewer_id, treat as creating a pending approval request.
		if strings.TrimSpace(body.ApprovalID) == "" && strings.TrimSpace(body.ReviewerID) == "" {
			rec, err := desk.RequestApproval(r.Context(), ApprovalRequest{
				TicketID:    body.TicketID,
				OrderID:     body.OrderID,
				Action:      body.Action,
				AmountMinor: body.AmountMinor,
				Currency:    body.Currency,
				PolicyHash:  body.PolicyHash,
				RequestedBy: body.RequestedBy,
				Note:        body.Note,
			})
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_approval_request", err.Error())
				return
			}
			writeJSON(w, http.StatusCreated, rec)
			return
		}

		approvalID := strings.TrimSpace(body.ApprovalID)
		if approvalID == "" {
			// Single-call request+decide convenience: still enforces self-approval & exact payload hash.
			reqRec, err := desk.RequestApproval(r.Context(), ApprovalRequest{
				TicketID:    body.TicketID,
				OrderID:     body.OrderID,
				Action:      body.Action,
				AmountMinor: body.AmountMinor,
				Currency:    body.Currency,
				PolicyHash:  body.PolicyHash,
				RequestedBy: body.RequestedBy,
				Note:        body.Note,
			})
			if err != nil {
				writeJSONError(w, http.StatusBadRequest, "invalid_approval_request", err.Error())
				return
			}
			approvalID = reqRec.ApprovalID
		}

		rec, err := desk.DecideApproval(r.Context(), approvalID, body.ReviewerID, body.Decision, body.Note)
		if err != nil {
			status, code := mapDeskError(err)
			writeJSONError(w, status, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})

	mux.HandleFunc("/execute", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var req ExecuteRequest
		if err := decodeJSON(r.Body, &req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		res, err := desk.Execute(r.Context(), req)
		if err != nil {
			status, code := mapDeskError(err)
			writeJSON(w, status, map[string]any{
				"error":           code,
				"message":         err.Error(),
				"status":          res.Status,
				"idempotency_key": res.IdempotencyKey,
				"payload_hash":    res.PayloadHash,
				"evaluation":      res.Evaluation,
			})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/reconcile", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		var body struct {
			IdempotencyKey string `json:"idempotency_key"`
			Resolution     string `json:"resolution"`
			UpstreamRef    string `json:"upstream_ref"`
			ReviewerID     string `json:"reviewer_id"`
		}
		if err := decodeJSON(r.Body, &body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		rec, err := desk.ReconcilePending(r.Context(), body.IdempotencyKey, body.Resolution, body.UpstreamRef, body.ReviewerID)
		if err != nil {
			status, code := mapDeskError(err)
			writeJSONError(w, status, code, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})

	mux.HandleFunc("/dossier/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		ticketID := strings.TrimPrefix(r.URL.Path, "/dossier/")
		ticketID = strings.Trim(ticketID, "/")
		if ticketID == "" {
			writeJSONError(w, http.StatusBadRequest, "bad_request", "ticketId is required in /dossier/:ticketId")
			return
		}
		dossier, err := desk.ExportDossier(r.Context(), ticketID)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		wantsHTML := strings.EqualFold(r.URL.Query().Get("format"), "html") ||
			strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html")
		if wantsHTML {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, RenderDossierHTML(dossier))
			return
		}
		raw, err := RenderDossierJSON(dossier)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "encode_error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	return mux
}

func mapDeskError(err error) (int, string) {
	switch {
	case errors.Is(err, ErrPilotModeBlocked):
		return http.StatusForbidden, "pilot_mode_blocked"
	case errors.Is(err, ErrSelfApprovalRejected):
		return http.StatusForbidden, "self_approval_rejected"
	case errors.Is(err, ErrUnauthorizedReviewer):
		return http.StatusForbidden, "unauthorized_reviewer"
	case errors.Is(err, ErrApprovalPayloadMismatch):
		return http.StatusForbidden, "approval_payload_mismatch"
	case errors.Is(err, ErrOutOfPolicy), errors.Is(err, ErrExceedsRemainingBalance):
		return http.StatusForbidden, "out_of_policy"
	case errors.Is(err, ErrApprovalRequired):
		return http.StatusAccepted, "approval_required"
	case errors.Is(err, ErrApprovalNotFound):
		return http.StatusNotFound, "approval_not_found"
	case errors.Is(err, ErrApprovalNotPending), errors.Is(err, ErrApprovalNotApproved), errors.Is(err, ErrApprovalExpired):
		return http.StatusConflict, "approval_invalid_state"
	case errors.Is(err, ErrPendingReconciliation):
		return http.StatusConflict, "pending_reconciliation"
	case errors.Is(err, ErrMutualExclusion):
		return http.StatusConflict, "mutual_exclusion"
	case errors.Is(err, ErrAlreadyActed):
		return http.StatusConflict, "already_acted"
	case errors.Is(err, ErrLostAcknowledgement):
		return http.StatusGatewayTimeout, "lost_acknowledgement"
	case errors.Is(err, ErrUpstreamRejected):
		return http.StatusBadGateway, "upstream_rejected"
	default:
		return http.StatusBadRequest, "bad_request"
	}
}

func decodeJSON(body io.Reader, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(body, 2<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("empty request body")
	}
	return json.Unmarshal(raw, dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, _ := json.MarshalIndent(v, "", "  ")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error":   code,
		"message": message,
	})
}
