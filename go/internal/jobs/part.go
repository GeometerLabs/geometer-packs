package jobs

import (
	"regexp"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/runtime"
)

var jobCaseRefRe = regexp.MustCompile(`^j-\d+$`)

// OwnsCase reports whether a case reference ("j-14") belongs to the jobs template.
func OwnsCase(ref string) bool {
	return jobCaseRefRe.MatchString(strings.ToLower(strings.TrimSpace(ref)))
}

// ClaimOwner implements read-only multi-part routing claim scoring for owner/staff messages.
func (a *Agent) ClaimOwner(m messaging.InboundMessage) runtime.Claim {
	text := strings.TrimSpace(m.Text)
	if staffCmdRe.MatchString(text) {
		return runtime.ClaimCommand
	}
	if jobRefRe.MatchString(text) {
		return runtime.ClaimWords
	}
	return runtime.ClaimNone
}

// ClaimCustomer implements read-only multi-part routing claim scoring for customer messages.
func (a *Agent) ClaimCustomer(m messaging.InboundMessage) runtime.Claim {
	if m.Reply != nil && (approveBtnRe.MatchString(m.Reply.ID) || declineBtnRe.MatchString(m.Reply.ID)) {
		return runtime.ClaimCommand
	}
	if job, _ := a.Store.LatestJobForCustomer(m.From); job != nil {
		if statusQueryRe.MatchString(m.Text) || paidClaimRe.MatchString(m.Text) || disputeRe.MatchString(m.Text) {
			return runtime.ClaimOpen
		}
		if job.Status == StatusEstimateSent || job.Status == StatusExtraWorkPending {
			return runtime.ClaimOpen
		}
		return runtime.ClaimWords
	}
	if matchBrandOrGarment(a.Settings, m.Text) != "" {
		return runtime.ClaimWords
	}
	return runtime.ClaimNew
}

// HoldsCase reports whether the customer phone has any job card in this store.
func (a *Agent) HoldsCase(conversation string) bool {
	job, _ := a.Store.LatestJobForCustomer(conversation)
	return job != nil
}
