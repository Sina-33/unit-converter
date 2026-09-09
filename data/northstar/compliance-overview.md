# Northstar Technologies — Compliance Overview

## 1. Current Certifications and Attestations

| Framework | Status | Detail |
|---|---|---|
| SOC 2 Type II | Certified | Renewed annually; most recent report issued this fiscal year, covering the trailing 12-month period. AWS is included as a sub-service organization via the carve-out method. |
| GDPR / UK GDPR | Compliant (self-assessed) | DPA with SCCs available on request; no statutory DPO appointed (see Data Privacy Policy, Section 10). |
| CCPA | Compliant (self-assessed) | Does not sell personal data. |
| ISO 27001 | **Not certified** | In planning; pre-audit gap assessment not yet performed. No committed certification date. |
| PCI DSS | Not applicable | Northstar does not process payment card data directly; billing is handled through a PCI-compliant third-party payment processor. |
| HIPAA | Not applicable | Northstar does not process protected health information. |

## 2. Regulatory Applicability by Customer Geography

- **United States customers:** FMCSA hours-of-service rules are enforced in
  the platform's driver-scheduling module (Product Documentation, Section
  2.3). CCPA applies to California-resident personal data.
- **United Kingdom / EU customers:** UK/EU GDPR applies; data residency is
  maintained in eu-west-2 with the single-region limitation described in the
  Technical Architecture Overview, Section 1 and Section 7.
- **Canada:** Northstar does not currently support Canadian hours-of-service
  rules (Product Documentation, Section 2.3) and has not assessed PIPEDA
  compliance requirements in detail, as Northstar has no active Canadian
  customers as of this document's publication.

## 3. Audit Rights

Enterprise customers may request a security questionnaire response and the
SOC 2 report executive summary. Northstar does not generally grant customers
the right to perform their own on-site or remote technical audits of
production infrastructure; this is a frequent negotiation point in
Enterprise contracts and requires Legal and CISO approval to grant as an
exception.

## 4. Open Compliance Gaps (Tracked)

The following gaps are formally tracked and should be disclosed accurately
in any proposal or compliance questionnaire response:

1. No ISO 27001 certification (Section 1).
2. No statutory Data Protection Officer appointed (Data Privacy Policy,
   Section 10).
3. No cross-region disaster-recovery replica for UK/EU tenant data
   (Technical Architecture Overview, Section 7).
4. MFA not enforced for all customer user roles, only administrators
   (Technical Architecture Overview, Section 4; Security Policy, Section 9,
   exception SEC-2024-014).
5. No live, full-scale disaster-recovery failover drill performed to date
   (Operational Procedures, Section 6).

Sales and proposal teams must not represent any of the above as resolved or
scheduled for a specific date unless Product Management and the CISO have
approved updated language.
