# Proposal: Northstar Fleet OS for Acme Regional Logistics

**Prepared for:** Acme Regional Logistics ("Acme")
**Prepared by:** Northstar Technologies Sales Engineering
**Fleet size:** 180 vehicles (mixed dry van and temperature-controlled)
**Prospective plan:** Enterprise

## 1. Business Requirements

Acme has identified the following requirements as part of its vendor
selection process. This proposal responds to each.

### R1 — Single Sign-On

Acme requires SAML-based single sign-on (SSO) integration with its corporate
Okta identity provider for all platform users at go-live.

**Response:** Northstar Fleet OS will support SAML SSO integration with
Acme's Okta tenant, targeted for delivery within the first quarter of the
engagement.

### R2 — Guaranteed Uptime

Acme requires a contractually guaranteed 99.95% uptime commitment across the
full platform, including the Connect API and reporting modules, with
financial penalties for non-compliance from day one of the contract.

**Response:** Northstar commits to 99.95% uptime across the entire platform,
including Connect API and Analytics, backed by service credits as described
in our Service Level Agreement.

### R3 — Data Residency and Disaster Recovery

Acme operates exclusively in the United States and requires full multi-region
disaster recovery with a Recovery Time Objective (RTO) of under 2 hours,
contractually guaranteed.

**Response:** Northstar's US infrastructure provides multi-region disaster
recovery (us-east-1 primary, us-west-2 standby) with a documented RTO target
of 4 hours, achieved through automated cross-region replication. This
architecture has been validated through tabletop exercises. A live full-scale
failover drill has not yet been performed in production; Northstar recommends
scheduling a joint failover exercise during onboarding if Acme requires
validated confidence in the 4-hour target before go-live.

### R4 — Canadian Expansion Support

Acme is evaluating expansion into Ontario and Quebec within the next 18
months and requires the platform to support Canadian hours-of-service
regulations for that expansion.

**Response:** Northstar Fleet OS does not currently support Canadian
hours-of-service regulations. This would need to be scoped as a custom
engineering initiative, and Northstar cannot commit to a delivery date within
Acme's stated 18-month window without a dedicated discovery phase.

### R5 — Security Certifications

Acme's procurement policy requires vendors handling driver personal data to
hold either ISO 27001 or an equivalent certification, or to provide a
compensating-controls justification acceptable to Acme's security team.

**Response:** Northstar holds SOC 2 Type II certification, renewed annually,
and is not currently ISO 27001 certified. Northstar's SOC 2 report and a
completed security questionnaire can be provided to support a
compensating-controls review by Acme's security team.

### R6 — Multi-Factor Authentication

Acme requires MFA to be enforced for all user roles, not only
administrators, given the sensitivity of driver personal data handled by
dispatchers.

**Response:** Northstar currently enforces MFA for administrator roles.
Extending mandatory MFA to all roles is on Northstar's roadmap; Northstar
will confirm timing during contract negotiation and can discuss interim
compensating controls (e.g., IP allowlisting for dispatcher access) if
required before general availability of all-role MFA.

### R7 — 24/7 Phone Support

Acme's operations run continuously across three shifts and require 24/7
phone support with a guaranteed 30-minute response time for critical issues.

**Response:** Northstar's standard support model provides 24/7 on-call
coverage for Severity 1 issues under the Enterprise Support Addendum, with a
1-hour response target, delivered via phone callback rather than a
continuously staffed phone line. Continuous 24/7 staffed phone support is not
part of Northstar's current support model at any tier.

### R8 — TMS Integration

Acme uses Oracle Transportation Management (OTM) and requires native
integration for shipment and telemetry data exchange.

**Response:** Northstar's Connect API supports McLeod Software and Trimble
TMS today. Oracle Transportation Management is not currently a supported
integration. Northstar can scope a custom Connect API integration as a
professional-services engagement; timeline and cost would depend on OTM's
API capabilities and would require a separate statement of work.

## 2. Commercial Summary

Based on a 180-vehicle Enterprise deployment with the Enterprise Support
Addendum, Analytics add-on, and a custom OTM integration workstream, the
estimated first-year cost is $612,000, comprising platform subscription,
Analytics add-on, Enterprise Support Addendum, and a professional-services
budget of $85,000 for the OTM integration discovery and initial build.

## 3. Implementation Timeline

Northstar proposes a 10-week implementation timeline: 4 weeks standard
onboarding (see Operational Procedures, Section 1) extended by an additional
6 weeks to accommodate SSO integration, the OTM integration discovery phase,
and driver training across three shifts.

This proposal was drafted by Sales Engineering for internal review prior to
being sent to Acme, and has not yet received the Product, Engineering,
Security, and Legal sign-off required by the Pricing Guidelines, Section 5,
for any response that departs from documented platform capabilities.
