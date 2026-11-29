package counterofferroute

// WaitingSQL uses the application alias a. Persisted attribution protects reads
// even while the new bank waiting event is delayed. Accepted legacy paths stay
// in FORMALIZING and are deliberately excluded.
const WaitingSQL = `(a.status='TERMS_NEGOTIATION' OR (a.status='OFFER_AVAILABLE' AND EXISTS(
 SELECT 1 FROM partner_applications p JOIN offers o ON o.application_id=p.application_id
 WHERE p.application_id=a.id AND o.is_active AND o.kind='COUNTER_OFFER')))`
const StatusSQL = `CASE WHEN ` + WaitingSQL + ` THEN 'TERMS_NEGOTIATION' ELSE a.status END`
