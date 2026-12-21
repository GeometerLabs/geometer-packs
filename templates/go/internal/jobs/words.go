package jobs

import (
	"fmt"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/slots"
)

// WordPack holds all fixed customer-facing templates for one language (en, hi, ml, kn).
// Every amount, job ID, version, date, and approved fact is filled deterministically via slots.Fill.
type WordPack struct {
	IntakeRepair     string // {0}=shop, {1}=jobID, {2}=visitCharge, {3}=brands, {4}=area, {5}=hours, {6}=note
	IntakeAlteration string // {0}=shop, {1}=jobID, {2}=garments, {3}=hours, {4}=trialPart, {5}=note
	VisitBooked      string // {0}=jobID, {1}=techName, {2}=slotDate, {3}=slotStart, {4}=slotEnd, {5}=advancePart
	VisitSlotTaken   string // {0}=slotDate, {1}=slotStart
	EstimateCard     string // {0}=jobID, {1}=version, {2}=lines, {3}=total, {4}=trialPart
	ExtraWorkCard    string // {0}=jobID, {1}=version, {2}=lines, {3}=total
	EstimateApproved string // {0}=jobID, {1}=version, {2}=total
	EstimateDeclined string // {0}=jobID, {1}=version
	EstimateMismatch string // {0}=jobID, {1}=activeVersion, {2}=activeTotal
	EstimateReminder string // {0}=jobID, {1}=version, {2}=total
	// Aftercare (repair mode, optional): dates are shown as "2 Jan 2006".
	WarrantyReminder     string // {0}=shop, {1}=item, {2}=jobID, {3}=warrantyEndDate
	ServiceReminder      string // {0}=shop, {1}=item, {2}=jobID, {3}=serviceDueDate
	WarrantyAnswerActive string // {0}=jobID, {1}=warrantyEndDate
	WarrantyAnswerEnded  string // {0}=jobID, {1}=warrantyEndDate
	// Owner prompt when a customer writes back after a service reminder (repair mode, aftercare on).
	OwnerVisitPrompt          string // {0}=newJobID, {1}=customerPhone, {2}=earlierJobID, {3}=item, {4}=theirMessage (has a Book button)
	OwnerVisitPromptNoBooking string // same slots; used when the shop has no visit booking, so no button
	OwnerVisitBooked          string // {0}=jobID, {1}=technician, {2}=date, {3}=startTime
	OwnerVisitNoSlot          string // {0}=jobID
	BtnBookVisit              string
	StatusInProgress          string // {0}=jobID, {1}=statusLabel
	StatusReadyTrial          string // {0}=jobID, {1}=shop, {2}=trialDate
	StatusReadyPickup         string // {0}=jobID, {1}=shop, {2}=balanceText
	StatusDisputed            string // {0}=jobID
	StatusNoJob               string // {0}=shop
	ReadyForTrialMsg          string // {0}=shop, {1}=jobID, {2}=trialDate
	ReadyForPickupMsg         string // {0}=shop, {1}=jobID, {2}=balanceText
	HandoverUnpaid            string // {0}=jobID, {1}=balanceText
	HandoverPaid              string // {0}=jobID
	PaymentVerified           string // {0}=jobID, {1}=amount, {2}=balanceText
	PaymentClaimAck           string // {0}=jobID, {1}=balanceText
	DisputeAck                string // {0}=jobID
	DisputeResolved           string // {0}=jobID, {1}=statusLabel
	RefundDone                string // {0}=jobID, {1}=amount
	RefundHeld                string // {0}=jobID, {1}=amount
	BtnApprove                string
	BtnDecline                string
	BtnTalkOwner              string
	StatusLabels              map[JobStatus]string
}

var wordPacks = map[string]WordPack{
	"en": {
		IntakeRepair:     "Thank you for contacting {0}. Job card {1} is opened. Approved visit/inspection charge: {2}. Brands handled: {3}. Service area: {4}. Hours: {5}. {6}",
		IntakeAlteration: "Thank you for contacting {0}. Job card {1} is logged. Garments handled: {2}. Hours: {3}.{4} {5}",
		VisitBooked:      "Visit booked for job {0} with {1} on {2} ({3}-{4}).{5}",
		VisitSlotTaken:   "Sorry, the slot on {0} at {1} is already booked. Please choose another available time.",
		EstimateCard:     "Estimate for job {0} ({1}):\n{2}\nExact total: {3}.{4}\nPlease approve this exact total before work starts.",
		ExtraWorkCard:    "Updated estimate for job {0} ({1}) with extra work/parts:\n{2}\nNew exact total: {3}.\nYour earlier approval is voided. Work waits until you approve this new exact total.",
		EstimateApproved: "Confirmed! You approved {1} for job {0} (exact total {2}). Work is now in progress.",
		EstimateDeclined: "Understood. Estimate {1} for job {0} has been declined and the owner has been notified.",
		EstimateMismatch: "Cannot approve: job {0} requires exact approval of {1} ({2}). Please review the latest estimate.",
		EstimateReminder: "Gentle reminder: estimate {1} for job {0} (exact total {2}) is still waiting for your approval. Reply Approve or Decline. (This is our only reminder.)",
		// Aftercare wording for en.
		WarrantyReminder:     "Reminder from {0}: the repair warranty on your {1} (job {2}) ends on {3}. If there is any problem, please reply before then.",
		ServiceReminder:      "Reminder from {0}: your {1} (job {2}) is due for service on {3}. Reply to this message to book a visit.",
		WarrantyAnswerActive: "Job {0}: your repair warranty is active until {1}.",
		WarrantyAnswerEnded:  "Job {0}: your repair warranty ended on {1}.",
		// Owner visit-prompt wording for en.
		OwnerVisitPrompt:          "A customer ({1}) wrote back after the service reminder for job {2} ({3}) and asked for a visit. New job card {0}: \"{4}\". Press Book a visit to give them the next free slot.",
		OwnerVisitPromptNoBooking: "A customer ({1}) wrote back after the service reminder for job {2} ({3}) and asked for a visit. New job card {0}: \"{4}\". Please call them to arrange it.",
		OwnerVisitBooked:          "Visit booked for job {0} with {1} on {2} at {3}. The customer has been told.",
		OwnerVisitNoSlot:          "No free visit slot in the next 14 days for job {0}. Please call the customer to arrange a time.",
		BtnBookVisit:              "Book a visit",
		StatusInProgress:          "Job {0} is currently: {1}. It is NOT ready for pickup yet. We will message you as soon as staff marks it ready.",
		StatusReadyTrial:          "Job {0} at {1} is ready for trial{2}.",
		StatusReadyPickup:         "Job {0} at {1} is ready for pickup. {2}",
		StatusDisputed:            "Job {0} is currently marked as disputed and stays open until the owner resolves it directly with you.",
		StatusNoJob:               "No active job card was found for your number at {0}. Send your item details to open one.",
		ReadyForTrialMsg:          "{0}: Job {1} is ready for trial{2}. Please visit during shop hours.",
		ReadyForPickupMsg:         "{0}: Job {1} is ready for pickup! {2}",
		HandoverUnpaid:            "Job {0} has been handed over. {1}",
		HandoverPaid:              "Job {0} has been handed over and paid in full. Thank you!",
		PaymentVerified:           "Payment of {1} for job {0} is verified. {2}",
		PaymentClaimAck:           "Thank you — we have alerted the owner to verify your payment for job {0}. Balance remains unpaid until confirmed ({1}).",
		DisputeAck:                "Your dispute on job {0} has been recorded. Reminders are paused and the job stays open until the owner resolves it.",
		DisputeResolved:           "The owner has resolved the dispute on job {0}. Current status: {1}.",
		RefundDone:                "Refund of {1} for job {0} has been processed.",
		RefundHeld:                "Refund of {1} for job {0} is above the auto-limit and is waiting for owner approval.",
		BtnApprove:                "Approve",
		BtnDecline:                "Decline",
		BtnTalkOwner:              "Talk to owner",
		StatusLabels: map[JobStatus]string{
			StatusIntake:           "logged (awaiting inspection/estimate)",
			StatusVisitBooked:      "technician visit booked",
			StatusEstimateSent:     "estimate sent (awaiting your approval)",
			StatusEstimateApproved: "estimate approved",
			StatusInProgress:       "work in progress",
			StatusExtraWorkPending: "extra work pending your fresh approval",
			StatusReadyForTrial:    "ready for trial",
			StatusReadyForPickup:   "ready for pickup",
			StatusHandedOver:       "handed over",
			StatusClosed:           "closed",
			StatusDisputed:         "disputed (open with owner)",
			StatusCancelled:        "cancelled",
		},
	},
	"hi": {
		IntakeRepair:     "{0} से संपर्क करने के लिए धन्यवाद। जॉब कार्ड {1} खुल गया है। स्वीकृत विज़िट शुल्क: {2}। ब्रांड: {3}। क्षेत्र: {4}। समय: {5}। {6}",
		IntakeAlteration: "{0} से संपर्क करने के लिए धन्यवाद। जॉब कार्ड {1} दर्ज हो गया है। कपड़े: {2}। समय: {3}।{4} {5}",
		VisitBooked:      "जॉब {0} के लिए {1} के साथ {2} ({3}-{4}) का विज़िट स्लॉट बुक हो गया है।{5}",
		VisitSlotTaken:   "माफ़ कीजिए, {0} को {1} का स्लॉट पहले से बुक है। कृपया दूसरा समय चुनें।",
		EstimateCard:     "जॉब {0} ({1}) का एस्टिमेट:\n{2}\nकुल राशि: {3}।{4}\nकाम शुरू करने से पहले कृपया इस सटीक राशि की मंज़ूरी दें।",
		ExtraWorkCard:    "जॉब {0} ({1}) का नया एस्टिमेट (अतिरिक्त पार्ट्स/काम):\n{2}\nनई कुल राशि: {3}।\nपिछली मंज़ूरी रद्द हो गई है। नई राशि की मंज़ूरी के बाद ही काम आगे बढ़ेगा।",
		EstimateApproved: "पुष्टि हो गई! आपने जॉब {0} के लिए {1} (कुल {2}) मंजूर किया है। काम शुरू हो गया है।",
		EstimateDeclined: "ठीक है। जॉब {0} का एस्टिमेट {1} अस्वीकार कर दिया गया है और मालिक को सूचित कर दिया गया है।",
		EstimateMismatch: "मंज़ूरी नहीं हो सकी: जॉब {0} के लिए {1} ({2}) की सटीक मंज़ूरी ज़रूरी है।",
		EstimateReminder: "अनुस्मारक: जॉब {0} का एस्टिमेट {1} (कुल {2}) आपकी मंज़ूरी के लिए रुका है। Approve या Decline लिखें। (यह एकमात्र रिमाइंडर है।)",
		// Aftercare wording for hi (machine-written, waiting for a native speaker's review).
		WarrantyReminder:     "{0} की ओर से याद दिलाना: आपके {1} (जॉब {2}) की रिपेयर वारंटी {3} को खत्म हो रही है। कोई समस्या हो तो कृपया तब तक जवाब दें।",
		ServiceReminder:      "{0} की ओर से याद दिलाना: आपके {1} (जॉब {2}) की सर्विस {3} को देय है। विज़िट बुक करने के लिए इस संदेश का जवाब दें।",
		WarrantyAnswerActive: "जॉब {0}: आपकी रिपेयर वारंटी {1} तक चालू है।",
		WarrantyAnswerEnded:  "जॉब {0}: आपकी रिपेयर वारंटी {1} को खत्म हो चुकी है।",
		// Owner visit-prompt wording for hi (machine-written, waiting for a native speaker's review).
		OwnerVisitPrompt:          "एक ग्राहक ({1}) ने जॉब {2} ({3}) के सर्विस रिमाइंडर के बाद जवाब दिया और विज़िट माँगी। नया जॉब कार्ड {0}: \"{4}\"। अगला खाली स्लॉट देने के लिए \"विज़िट बुक करें\" दबाएँ।",
		OwnerVisitPromptNoBooking: "एक ग्राहक ({1}) ने जॉब {2} ({3}) के सर्विस रिमाइंडर के बाद जवाब दिया और विज़िट माँगी। नया जॉब कार्ड {0}: \"{4}\"। कृपया उन्हें फ़ोन करके समय तय करें।",
		OwnerVisitBooked:          "जॉब {0} की विज़िट {1} के साथ {2} को {3} बजे बुक हो गई। ग्राहक को बता दिया गया है।",
		OwnerVisitNoSlot:          "अगले 14 दिनों में जॉब {0} के लिए कोई खाली विज़िट स्लॉट नहीं है। कृपया ग्राहक को फ़ोन करके समय तय करें।",
		BtnBookVisit:              "विज़िट बुक करें",
		StatusInProgress:          "जॉब {0} की वर्तमान स्थिति: {1}। यह अभी पिकअप के लिए तैयार नहीं है। स्टाफ द्वारा तैयार मार्क करते ही हम संदेश भेजेंगे।",
		StatusReadyTrial:          "{1} पर जॉब {0} ट्रायल के लिए तैयार है{2}।",
		StatusReadyPickup:         "{1} पर जॉब {0} पिकअप के लिए तैयार है। {2}",
		StatusDisputed:            "जॉब {0} विवाद (disputed) में दर्ज है और मालिक के समाधान तक खुला रहेगा।",
		StatusNoJob:               "{0} में आपके नंबर पर कोई सक्रिय जॉब कार्ड नहीं मिला।",
		ReadyForTrialMsg:          "{0}: जॉब {1} ट्रायल के लिए तैयार है{2}। कृपया दुकान के समय में आएं।",
		ReadyForPickupMsg:         "{0}: जॉब {1} पिकअप के लिए तैयार है! {2}",
		HandoverUnpaid:            "जॉब {0} सौंप दिया गया है। {1}",
		HandoverPaid:              "जॉब {0} सौंप दिया गया है और पूरा भुगतान प्राप्त हो गया है। धन्यवाद!",
		PaymentVerified:           "जॉब {0} के लिए {1} का भुगतान सत्यापित हो गया है। {2}",
		PaymentClaimAck:           "धन्यवाद — हमने मालिक को जॉब {0} के भुगतान की जाँच के लिए सूचित कर दिया है। पुष्टि होने तक बकाया बना रहेगा ({1})।",
		DisputeAck:                "जॉब {0} पर आपका विवाद दर्ज हो गया है। रिमाइंडर रोक दिए गए हैं और मालिक के समाधान तक यह खुला रहेगा।",
		DisputeResolved:           "मालिक ने जॉब {0} का विवाद सुलझा दिया है। वर्तमान स्थिति: {1}।",
		RefundDone:                "जॉब {0} के लिए {1} का रिफंड पूरा हो गया है।",
		RefundHeld:                "जॉब {0} के लिए {1} का रिफंड सीमा से ऊपर है और मालिक की मंज़ूरी के लिए रुका है।",
		BtnApprove:                "मंज़ूर करें",
		BtnDecline:                "अस्वीकार करें",
		BtnTalkOwner:              "मालिक से बात करें",
		StatusLabels: map[JobStatus]string{
			StatusIntake:           "दर्ज (जाँच/एस्टिमेट बाकी)",
			StatusVisitBooked:      "टेक्नीशियन विज़िट बुक",
			StatusEstimateSent:     "एस्टिमेट भेजा गया (मंज़ूरी बाकी)",
			StatusEstimateApproved: "एस्टिमेट मंजूर",
			StatusInProgress:       "काम चल रहा है",
			StatusExtraWorkPending: "अतिरिक्त काम के लिए नई मंज़ूरी बाकी",
			StatusReadyForTrial:    "ट्रायल के लिए तैयार",
			StatusReadyForPickup:   "पिकअप के लिए तैयार",
			StatusHandedOver:       "सौंप दिया गया",
			StatusClosed:           "बंद",
			StatusDisputed:         "विवाद में (मालिक के पास खुला)",
			StatusCancelled:        "रद्द",
		},
	},
	"ml": {
		IntakeRepair:     "{0}-ലേക്ക് ബന്ധപ്പെട്ടതിന് നന്ദി. ജോബ് കാർഡ് {1} തുറന്നു. അംഗീകൃത വിസിറ്റ് ചാർജ്: {2}. ബ്രാൻഡുകൾ: {3}. പ്രദേശം: {4}. സമയം: {5}. {6}",
		IntakeAlteration: "{0}-ലേക്ക് ബന്ധപ്പെട്ടതിന് നന്ദി. ജോബ് കാർഡ് {1} രേഖപ്പെടുത്തി. വസ്ത്രങ്ങൾ: {2}. സമയം: {3}.{4} {5}",
		VisitBooked:      "ജോബ് {0}-ന് {1} കൂടെ {2} ({3}-{4}) വിസിറ്റ് സ്ലോട്ട് ബുക്ക് ചെയ്തു.{5}",
		VisitSlotTaken:   "ക്ഷമിക്കണം, {0} {1} സ്ലോട്ട് ഇതിനകം ബുക്ക് ചെയ്തിട്ടുണ്ട്. മറ്റൊരു സമയം തിരഞ്ഞെടുക്കൂ.",
		EstimateCard:     "ജോബ് {0} ({1}) എസ്റ്റിമേറ്റ്:\n{2}\nആകെ തുക: {3}.{4}\nപണി തുടങ്ങുന്നതിന് മുമ്പ് ഈ കൃത്യമായ തുക അംഗീകരിക്കൂ.",
		ExtraWorkCard:    "ജോബ് {0} ({1}) പുതുക്കിയ എസ്റ്റിമേറ്റ് (അധിക പാർട്സ്/പണി):\n{2}\nപുതിയ ആകെ തുക: {3}.\nമുൻപത്തെ അനുമതി റദ്ദായി. പുതിയ തുക അംഗീകരിച്ചാലേ പണി തുടരൂ.",
		EstimateApproved: "സ്ഥിരീകരിച്ചു! ജോബ് {0}-ന്റെ {1} ({2}) നിങ്ങൾ അംഗീകരിച്ചു. പണി പുരോഗമിക്കുന്നു.",
		EstimateDeclined: "മനസ്സിലായി. ജോബ് {0}-ന്റെ എസ്റ്റിമേറ്റ് {1} നിരസിച്ചു; ഉടമയെ അറിയിച്ചിട്ടുണ്ട്.",
		EstimateMismatch: "അംഗീകരിക്കാനായില്ല: ജോബ് {0}-ന് {1} ({2}) കൃത്യമായി അംഗീകരിക്കണം.",
		EstimateReminder: "ഓർമ്മപ്പെടുത്തൽ: ജോബ് {0}-ന്റെ എസ്റ്റിമേറ്റ് {1} ({2}) നിങ്ങളുടെ അനുമതിക്കായി കാത്തിരിക്കുന്നു. (ഇത് ഒരേയൊരു ഓർമ്മപ്പെടുത്തലാണ്.)",
		// Aftercare wording for ml (machine-written, waiting for a native speaker's review).
		WarrantyReminder:     "{0}-ൽ നിന്നുള്ള ഓർമ്മപ്പെടുത്തൽ: നിങ്ങളുടെ {1} (ജോബ് {2}) റിപ്പയർ വാറന്റി {3}-ന് അവസാനിക്കും. എന്തെങ്കിലും പ്രശ്നമുണ്ടെങ്കിൽ അതിനുമുമ്പ് മറുപടി അയക്കൂ.",
		ServiceReminder:      "{0}-ൽ നിന്നുള്ള ഓർമ്മപ്പെടുത്തൽ: നിങ്ങളുടെ {1} (ജോബ് {2}) സർവീസ് {3}-ന് ആണ്. സന്ദർശനം ബുക്ക് ചെയ്യാൻ ഈ സന്ദേശത്തിന് മറുപടി അയക്കൂ.",
		WarrantyAnswerActive: "ജോബ് {0}: നിങ്ങളുടെ റിപ്പയർ വാറന്റി {1} വരെ സജീവമാണ്.",
		WarrantyAnswerEnded:  "ജോബ് {0}: നിങ്ങളുടെ റിപ്പയർ വാറന്റി {1}-ന് അവസാനിച്ചു.",
		// Owner visit-prompt wording for ml (machine-written, waiting for a native speaker's review).
		OwnerVisitPrompt:          "ഒരു ഉപഭോക്താവ് ({1}) ജോബ് {2} ({3}) സർവീസ് ഓർമ്മപ്പെടുത്തലിന് ശേഷം മറുപടി അയച്ച് സന്ദർശനം ആവശ്യപ്പെട്ടു. പുതിയ ജോബ് കാർഡ് {0}: \"{4}\". അടുത്ത ഒഴിഞ്ഞ സ്ലോട്ട് നൽകാൻ \"സന്ദർശനം ബുക്ക് ചെയ്യുക\" അമർത്തൂ.",
		OwnerVisitPromptNoBooking: "ഒരു ഉപഭോക്താവ് ({1}) ജോബ് {2} ({3}) സർവീസ് ഓർമ്മപ്പെടുത്തലിന് ശേഷം മറുപടി അയച്ച് സന്ദർശനം ആവശ്യപ്പെട്ടു. പുതിയ ജോബ് കാർഡ് {0}: \"{4}\". ദയവായി അവരെ വിളിച്ച് സമയം തീരുമാനിക്കൂ.",
		OwnerVisitBooked:          "ജോബ് {0}-ന്റെ സന്ദർശനം {1}-നൊപ്പം {2}-ന് {3}-ന് ബുക്ക് ചെയ്തു. ഉപഭോക്താവിനെ അറിയിച്ചിട്ടുണ്ട്.",
		OwnerVisitNoSlot:          "അടുത്ത 14 ദിവസത്തിൽ ജോബ് {0}-ന് ഒഴിഞ്ഞ സന്ദർശന സ്ലോട്ട് ഇല്ല. ദയവായി ഉപഭോക്താവിനെ വിളിച്ച് സമയം തീരുമാനിക്കൂ.",
		BtnBookVisit:              "സന്ദർശനം ബുക്ക് ചെയ്യുക",
		StatusInProgress:          "ജോബ് {0}-ന്റെ ഇപ്പോഴത്തെ നില: {1}. ഇത് ഇതുവരെ പിക്കപ്പിന് തയ്യാറായിട്ടില്ല. സ്റ്റാഫ് തയ്യാറാണെന്ന് രേഖപ്പെടുത്തുമ്പോൾ ഉടൻ അറിയിക്കാം.",
		StatusReadyTrial:          "{1}-ൽ ജോബ് {0} ട്രയലിന് തയ്യാറാണ്{2}.",
		StatusReadyPickup:         "{1}-ൽ ജോബ് {0} പിക്കപ്പിന് തയ്യാറാണ്. {2}",
		StatusDisputed:            "ജോബ് {0} തർക്കത്തിലായി (disputed) രേഖപ്പെടുത്തിയിരിക്കുന്നു; ഉടമ പരിഹരിക്കുന്നത് വരെ തുറന്നിരിക്കും.",
		StatusNoJob:               "{0}-ൽ നിങ്ങളുടെ നമ്പറിൽ സജീവ ജോബ് കാർഡ് ഇല്ല.",
		ReadyForTrialMsg:          "{0}: ജോബ് {1} ട്രയലിന് തയ്യാറാണ്{2}. ഷോപ്പ് സമയത്ത് വരിക.",
		ReadyForPickupMsg:         "{0}: ജോബ് {1} പിക്കപ്പിന് തയ്യാറാണ്! {2}",
		HandoverUnpaid:            "ജോബ് {0} കൈമാറി. {1}",
		HandoverPaid:              "ജോബ് {0} കൈമാറി, മുഴുവൻ തുകയും ലഭിച്ചു. നന്ദി!",
		PaymentVerified:           "ജോബ് {0}-ന്റെ {1} പേയ്മെന്റ് സ്ഥിരീകരിച്ചു. {2}",
		PaymentClaimAck:           "നന്ദി — ജോബ് {0}-ന്റെ പേയ്മെന്റ് പരിശോധിക്കാൻ ഉടമയെ അറിയിച്ചിട്ടുണ്ട്. സ്ഥിരീകരിക്കുന്നത് വരെ ബാലൻസ് നിലനിൽക്കും ({1}).",
		DisputeAck:                "ജോബ് {0}-ലെ നിങ്ങളുടെ പരാതി രേഖപ്പെടുത്തി. ഉടമ പരിഹരിക്കുന്നത് വരെ ഇത് തുറന്നിരിക്കും.",
		DisputeResolved:           "ഉടമ ജോബ് {0}-ലെ തർക്കം പരിഹരിച്ചു. ഇപ്പോഴത്തെ നില: {1}.",
		RefundDone:                "ജോബ് {0}-ന് {1} റീഫണ്ട് പൂർത്തിയായി.",
		RefundHeld:                "ജോബ് {0}-ന് {1} റീഫണ്ട് പരിധിക്ക് മുകളിലാണ്; ഉടമയുടെ അനുമതിക്കായി കാത്തിരിക്കുന്നു.",
		BtnApprove:                "അംഗീകരിക്കുക",
		BtnDecline:                "നിരസിക്കുക",
		BtnTalkOwner:              "ഉടമയോട് സംസാരിക്കുക",
		StatusLabels: map[JobStatus]string{
			StatusIntake:           "രേഖപ്പെടുത്തി (പരിശോധന/എസ്റ്റിമേറ്റ് കാത്തിരിക്കുന്നു)",
			StatusVisitBooked:      "ടെക്നീഷ്യൻ വിസിറ്റ് ബുക്ക് ചെയ്തു",
			StatusEstimateSent:     "എസ്റ്റിമേറ്റ് അയച്ചു (അനുമതി കാത്തിരിക്കുന്നു)",
			StatusEstimateApproved: "എസ്റ്റിമേറ്റ് അംഗീകരിച്ചു",
			StatusInProgress:       "പണി പുരോഗമിക്കുന്നു",
			StatusExtraWorkPending: "അധിക പണിക്ക് പുതിയ അനുമതി കാത്തിരിക്കുന്നു",
			StatusReadyForTrial:    "ട്രയലിന് തയ്യാറാണ്",
			StatusReadyForPickup:   "പിക്കപ്പിന് തയ്യാറാണ്",
			StatusHandedOver:       "കൈമാറി",
			StatusClosed:           "അടച്ചു",
			StatusDisputed:         "തർക്കത്തിൽ (ഉടമ പരിഹരിക്കണം)",
			StatusCancelled:        "റദ്ദാക്കി",
		},
	},
	"kn": {
		IntakeRepair:     "{0} ಸಂಪರ್ಕಿಸಿದ್ದಕ್ಕೆ ಧನ್ಯವಾದಗಳು. ಜಾಬ್ ಕಾರ್ಡ್ {1} ತೆರೆಯಲಾಗಿದೆ. ಅನುಮೋದಿತ ವಿಸಿಟ್ ಶುಲ್ಕ: {2}. ಬ್ರ್ಯಾಂಡ್‌ಗಳು: {3}. ಪ್ರದೇಶ: {4}. ಸಮಯ: {5}. {6}",
		IntakeAlteration: "{0} ಸಂಪರ್ಕಿಸಿದ್ದಕ್ಕೆ ಧನ್ಯವಾದಗಳು. ಜಾಬ್ ಕಾರ್ಡ್ {1} ದಾಖಲಾಗಿದೆ. ಬಟ್ಟೆಗಳು: {2}. ಸಮಯ: {3}.{4} {5}",
		VisitBooked:      "ಜಾಬ್ {0} ಗಾಗಿ {1} ಜೊತೆ {2} ({3}-{4}) ವಿಸಿಟ್ ಸ್ಲಾಟ್ ಬುಕ್ ಆಗಿದೆ.{5}",
		VisitSlotTaken:   "ಕ್ಷಮಿಸಿ, {0} ರಂದು {1} ಸ್ಲಾಟ್ ಈಗಾಗಲೇ ಬುಕ್ ಆಗಿದೆ. ದಯವಿಟ್ಟು ಬೇರೆ ಸಮಯ ಆಯ್ಕೆಮಾಡಿ.",
		EstimateCard:     "ಜಾಬ್ {0} ({1}) ಅಂದಾಜು:\n{2}\nಒಟ್ಟು ಮೊತ್ತ: {3}.{4}\nಕೆಲಸ ಪ್ರಾರಂಭಿಸುವ ಮೊದಲು ಈ ನಿಖರ ಮೊತ್ತಕ್ಕೆ ಅನುಮೋದನೆ ನೀಡಿ.",
		ExtraWorkCard:    "ಜಾಬ್ {0} ({1}) ಹೊಸ ಅಂದಾಜು (ಹೆಚ್ಚುವರಿ ಭಾಗಗಳು/ಕೆಲಸ):\n{2}\nಹೊಸ ಒಟ್ಟು ಮೊತ್ತ: {3}.\nಹಿಂದಿನ ಅನುಮೋದನೆ ರದ್ದಾಗಿದೆ. ಹೊಸ ಮೊತ್ತಕ್ಕೆ ಅನುಮೋದನೆ ನೀಡಿದ ನಂತರವೇ ಕೆಲಸ ಮುಂದುವರಿಯುತ್ತದೆ.",
		EstimateApproved: "ದೃಢಪಟ್ಟಿದೆ! ಜಾಬ್ {0} ಗಾಗಿ {1} (ಒಟ್ಟು {2}) ಅನುಮೋದಿಸಿದ್ದೀರಿ. ಕೆಲಸ ಪ್ರಗತಿಯಲ್ಲಿದೆ.",
		EstimateDeclined: "ಅರ್ಥವಾಯಿತು. ಜಾಬ್ {0} ರ ಅಂದಾಜು {1} ನಿರಾಕರಿಸಲಾಗಿದೆ ಮತ್ತು ಮಾಲೀಕರಿಗೆ ತಿಳಿಸಲಾಗಿದೆ.",
		EstimateMismatch: "ಅನುಮೋದಿಸಲು ಸಾಧ್ಯವಿಲ್ಲ: ಜಾಬ್ {0} ಗಾಗಿ {1} ({2}) ನಿಖರ ಅನುಮೋದನೆ ಬೇಕು.",
		EstimateReminder: "ನೆನಪಿಸುವಿಕೆ: ಜಾಬ್ {0} ರ ಅಂದಾಜು {1} ({2}) ನಿಮ್ಮ ಅನುಮೋದನೆಗಾಗಿ ಕಾಯುತ್ತಿದೆ. (ಇದು ಒಂದೇ ನೆನಪಿಸುವಿಕೆ.)",
		// Aftercare wording for kn (machine-written, waiting for a native speaker's review).
		WarrantyReminder:     "{0} ಕಡೆಯಿಂದ ನೆನಪಿಸುವಿಕೆ: ನಿಮ್ಮ {1} (ಜಾಬ್ {2}) ರಿಪೇರಿ ವಾರಂಟಿ {3} ರಂದು ಮುಗಿಯುತ್ತದೆ. ಏನಾದರೂ ಸಮಸ್ಯೆ ಇದ್ದರೆ ಅದಕ್ಕಿಂತ ಮೊದಲು ಉತ್ತರಿಸಿ.",
		ServiceReminder:      "{0} ಕಡೆಯಿಂದ ನೆನಪಿಸುವಿಕೆ: ನಿಮ್ಮ {1} (ಜಾಬ್ {2}) ಸರ್ವೀಸ್ {3} ರಂದು ಬಾಕಿ ಇದೆ. ಭೇಟಿ ಬುಕ್ ಮಾಡಲು ಈ ಸಂದೇಶಕ್ಕೆ ಉತ್ತರಿಸಿ.",
		WarrantyAnswerActive: "ಜಾಬ್ {0}: ನಿಮ್ಮ ರಿಪೇರಿ ವಾರಂಟಿ {1} ವರೆಗೆ ಚಾಲ್ತಿಯಲ್ಲಿದೆ.",
		WarrantyAnswerEnded:  "ಜಾಬ್ {0}: ನಿಮ್ಮ ರಿಪೇರಿ ವಾರಂಟಿ {1} ರಂದು ಮುಗಿದಿದೆ.",
		// Owner visit-prompt wording for kn (machine-written, waiting for a native speaker's review).
		OwnerVisitPrompt:          "ಒಬ್ಬ ಗ್ರಾಹಕರು ({1}) ಜಾಬ್ {2} ({3}) ಸರ್ವೀಸ್ ನೆನಪಿಸುವಿಕೆಯ ನಂತರ ಉತ್ತರಿಸಿ ಭೇಟಿ ಕೇಳಿದ್ದಾರೆ. ಹೊಸ ಜಾಬ್ ಕಾರ್ಡ್ {0}: \"{4}\". ಮುಂದಿನ ಖಾಲಿ ಸ್ಲಾಟ್ ನೀಡಲು \"ಭೇಟಿ ಬುಕ್ ಮಾಡಿ\" ಒತ್ತಿ.",
		OwnerVisitPromptNoBooking: "ಒಬ್ಬ ಗ್ರಾಹಕರು ({1}) ಜಾಬ್ {2} ({3}) ಸರ್ವೀಸ್ ನೆನಪಿಸುವಿಕೆಯ ನಂತರ ಉತ್ತರಿಸಿ ಭೇಟಿ ಕೇಳಿದ್ದಾರೆ. ಹೊಸ ಜಾಬ್ ಕಾರ್ಡ್ {0}: \"{4}\". ದಯವಿಟ್ಟು ಅವರಿಗೆ ಕರೆ ಮಾಡಿ ಸಮಯ ನಿಗದಿಪಡಿಸಿ.",
		OwnerVisitBooked:          "ಜಾಬ್ {0} ಭೇಟಿಯನ್ನು {1} ಜೊತೆ {2} ರಂದು {3} ಕ್ಕೆ ಬುಕ್ ಮಾಡಲಾಗಿದೆ. ಗ್ರಾಹಕರಿಗೆ ತಿಳಿಸಲಾಗಿದೆ.",
		OwnerVisitNoSlot:          "ಮುಂದಿನ 14 ದಿನಗಳಲ್ಲಿ ಜಾಬ್ {0} ಗೆ ಖಾಲಿ ಭೇಟಿ ಸ್ಲಾಟ್ ಇಲ್ಲ. ದಯವಿಟ್ಟು ಗ್ರಾಹಕರಿಗೆ ಕರೆ ಮಾಡಿ ಸಮಯ ನಿಗದಿಪಡಿಸಿ.",
		BtnBookVisit:              "ಭೇಟಿ ಬುಕ್ ಮಾಡಿ",
		StatusInProgress:          "ಜಾಬ್ {0} ಪ್ರಸ್ತುತ ಸ್ಥಿತಿ: {1}. ಇದು ಇನ್ನೂ ಪಿಕಪ್‌ಗೆ ಸಿದ್ಧವಾಗಿಲ್ಲ. ಸಿಬ್ಬಂದಿ ಸಿದ್ಧ ಎಂದು ಗುರುತಿಸಿದ ತಕ್ಷಣ ತಿಳಿಸುತ್ತೇವೆ.",
		StatusReadyTrial:          "{1} ನಲ್ಲಿ ಜಾಬ್ {0} ಟ್ರಯಲ್‌ಗೆ ಸಿದ್ಧವಾಗಿದೆ{2}.",
		StatusReadyPickup:         "{1} ನಲ್ಲಿ ಜಾಬ್ {0} ಪಿಕಪ್‌ಗೆ ಸಿದ್ಧವಾಗಿದೆ. {2}",
		StatusDisputed:            "ಜಾಬ್ {0} ವಿವಾದದಲ್ಲಿದೆ (disputed) ಮತ್ತು ಮಾಲೀಕರು ಬಗೆಹರಿಸುವವರೆಗೆ ತೆರೆದಿರುತ್ತದೆ.",
		StatusNoJob:               "{0} ನಲ್ಲಿ ನಿಮ್ಮ ಸಂಖ್ಯೆಗೆ ಸಕ್ರಿಯ ಜಾಬ್ ಕಾರ್ಡ್ ಇಲ್ಲ.",
		ReadyForTrialMsg:          "{0}: ಜಾಬ್ {1} ಟ್ರಯಲ್‌ಗೆ ಸಿದ್ಧವಾಗಿದೆ{2}. ಅಂಗಡಿ ಸಮಯದಲ್ಲಿ ಬನ್ನಿ.",
		ReadyForPickupMsg:         "{0}: ಜಾಬ್ {1} ಪಿಕಪ್‌ಗೆ ಸಿದ್ಧವಾಗಿದೆ! {2}",
		HandoverUnpaid:            "ಜಾಬ್ {0} ಹಸ್ತಾಂತರಿಸಲಾಗಿದೆ. {1}",
		HandoverPaid:              "ಜಾಬ್ {0} ಹಸ್ತಾಂತರಿಸಲಾಗಿದೆ ಮತ್ತು ಪೂರ್ಣ ಪಾವತಿ ಸ್ವೀಕರಿಸಲಾಗಿದೆ. ಧನ್ಯವಾದಗಳು!",
		PaymentVerified:           "ಜಾಬ್ {0} ಗಾಗಿ {1} ಪಾವತಿ ದೃಢಪಟ್ಟಿದೆ. {2}",
		PaymentClaimAck:           "ಧನ್ಯವಾದಗಳು — ಜಾಬ್ {0} ಪಾವತಿ ಪರಿಶೀಲಿಸಲು ಮಾಲೀಕರಿಗೆ ತಿಳಿಸಲಾಗಿದೆ. ದೃಢಪಡುವವರೆಗೆ ಬಾಕಿ ಉಳಿಯುತ್ತದೆ ({1}).",
		DisputeAck:                "ಜಾಬ್ {0} ಮೇಲಿನ ನಿಮ್ಮ ವಿವಾದ ದಾಖಲಾಗಿದೆ. ಮಾಲೀಕರು ಬಗೆಹರಿಸುವವರೆಗೆ ಇದು ತೆರೆದಿರುತ್ತದೆ.",
		DisputeResolved:           "ಮಾಲೀಕರು ಜಾಬ್ {0} ವಿವಾದವನ್ನು ಬಗೆಹರಿಸಿದ್ದಾರೆ. ಪ್ರಸ್ತುತ ಸ್ಥಿತಿ: {1}.",
		RefundDone:                "ಜಾಬ್ {0} ಗಾಗಿ {1} ಮರುಪಾವತಿ ಪೂರ್ಣಗೊಂಡಿದೆ.",
		RefundHeld:                "ಜಾಬ್ {0} ಗಾಗಿ {1} ಮರುಪಾವತಿ ಮಿತಿಗಿಂತ ಹೆಚ್ಚಿದ್ದು ಮಾಲೀಕರ ಅನುಮೋದನೆಗಾಗಿ ಕಾಯುತ್ತಿದೆ.",
		BtnApprove:                "ಅನುಮೋದಿಸಿ",
		BtnDecline:                "ನಿರಾಕರಿಸಿ",
		BtnTalkOwner:              "ಮಾಲೀಕರೊಂದಿಗೆ ಮಾತನಾಡಿ",
		StatusLabels: map[JobStatus]string{
			StatusIntake:           "ದಾಖಲಾಗಿದೆ (ಪರಿಶೀಲನೆ/ಅಂದಾಜು ಬಾಕಿ)",
			StatusVisitBooked:      "ಟೆಕ್ನೀಷಿಯನ್ ವಿಸಿಟ್ ಬುಕ್ ಆಗಿದೆ",
			StatusEstimateSent:     "ಅಂದಾಜು ಕಳುಹಿಸಲಾಗಿದೆ (ಅನುಮೋದನೆ ಬಾಕಿ)",
			StatusEstimateApproved: "ಅಂದಾಜು ಅನುಮೋದಿಸಲಾಗಿದೆ",
			StatusInProgress:       "ಕೆಲಸ ಪ್ರಗತಿಯಲ್ಲಿದೆ",
			StatusExtraWorkPending: "ಹೆಚ್ಚುವರಿ ಕೆಲಸಕ್ಕೆ ಹೊಸ ಅನುಮೋದನೆ ಬಾಕಿ",
			StatusReadyForTrial:    "ಟ್ರಯಲ್‌ಗೆ ಸಿದ್ಧವಾಗಿದೆ",
			StatusReadyForPickup:   "ಪಿಕಪ್‌ಗೆ ಸಿದ್ಧವಾಗಿದೆ",
			StatusHandedOver:       "ಹಸ್ತಾಂತರಿಸಲಾಗಿದೆ",
			StatusClosed:           "ಮುಚ್ಚಲಾಗಿದೆ",
			StatusDisputed:         "ವಿವಾದದಲ್ಲಿದೆ (ಮಾಲೀಕರ ಬಳಿ ತೆರೆದಿದೆ)",
			StatusCancelled:        "ರದ್ದಾಗಿದೆ",
		},
	},
}

// Pack returns the WordPack for lang, falling back to English.
func Pack(lang string) WordPack {
	if p, ok := wordPacks[lang]; ok {
		return p
	}
	return wordPacks["en"]
}

// FormatINR formats whole rupees using Geometer's shared Indian numbering formatter (₹1,800).
func FormatINR(inr int64) string {
	return language.FormatInrWhole(inr)
}

func formatBalance(lang string, remainingInr int64) string {
	if remainingInr <= 0 {
		switch lang {
		case "hi":
			return "पूरा भुगतान हो चुका है।"
		case "ml":
			return "മുഴുവൻ തുകയും അടച്ചു."
		case "kn":
			return "ಪೂರ್ಣ ಪಾವತಿ ಆಗಿದೆ."
		default:
			return "Paid in full."
		}
	}
	amt := FormatINR(remainingInr)
	switch lang {
	case "hi":
		return fmt.Sprintf("बकाया राशि: %s।", amt)
	case "ml":
		return fmt.Sprintf("ബാക്കി തുക: %s.", amt)
	case "kn":
		return fmt.Sprintf("ಬಾಕಿ ಮೊತ್ತ: %s.", amt)
	default:
		return fmt.Sprintf("Balance due: %s.", amt)
	}
}

func formatEstimateLines(items []EstimateItem) string {
	var parts []string
	for _, it := range items {
		q := it.Qty
		if q < 1 {
			q = 1
		}
		if q > 1 {
			parts = append(parts, fmt.Sprintf("- %s x%d: %s", it.Description, q, FormatINR(it.LineTotal())))
		} else {
			parts = append(parts, fmt.Sprintf("- %s: %s", it.Description, FormatINR(it.LineTotal())))
		}
	}
	return strings.Join(parts, "\n")
}

func formatIntakeReply(s *Settings, job *JobCard) string {
	p := Pack(job.Language)
	note := s.Facts.Note
	if note == "" {
		note = "Exact cost will be shared as an estimate after inspection."
	}
	if s.Mode == ModeAlteration {
		trialPart := ""
		if job.TrialDate != "" {
			trialPart = fmt.Sprintf(" Trial date noted: %s.", job.TrialDate)
		}
		return strings.TrimSpace(slots.Fill(
			p.IntakeAlteration,
			s.Name,
			job.ID,
			strings.Join(s.Facts.Garments, ", "),
			s.Facts.Hours,
			trialPart,
			note,
		))
	}
	return strings.TrimSpace(slots.Fill(
		p.IntakeRepair,
		s.Name,
		job.ID,
		FormatINR(s.Facts.VisitChargeInr),
		strings.Join(s.Facts.Brands, ", "),
		s.Facts.ServiceArea,
		s.Facts.Hours,
		note,
	))
}
