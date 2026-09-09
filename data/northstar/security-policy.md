# Northstar Technologies — Information Security Policy

**Owner:** Chief Information Security Officer (Elena Kowalski)
**Scope:** All Northstar employees, contractors, and production systems
supporting Northstar Fleet OS.

## 1. Purpose

This policy defines the minimum security controls required to protect
customer data, Northstar systems, and Northstar's business operations.

## 2. Access Control

- Access to production systems requires individual, non-shared credentials
  and multi-factor authentication (MFA) for all Northstar employees. This
  requirement applies to Northstar staff; see the Technical Architecture
  Overview, Section 4, for customer-facing MFA policy, which currently
  differs (MFA is mandatory for customer administrators only).
- Production access is granted on a least-privilege, role-based basis and
  reviewed quarterly by the security team.
- All production access is logged and retained for 12 months.

## 3. Vendor and Sub-Processor Management

Northstar maintains a list of approved sub-processors (currently: Amazon Web
Services, Datadog, Twilio for SMS notifications, and SendGrid for
transactional email). New sub-processors require CISO approval and, for
customers under a Data Processing Addendum (DPA), 30 days' advance notice
before being placed into production use.

## 4. Vulnerability Management

- External penetration testing is performed annually by an independent
  third party. The most recent test was completed in the second quarter of
  the current fiscal year; the executive summary is available to customers
  under NDA on request. Full findings are not shared externally.
- Critical and high-severity vulnerabilities identified through automated
  scanning are remediated within 15 and 30 days respectively of
  confirmation. Northstar does not currently commit to a remediation SLA for
  medium or low-severity findings.

## 5. Incident Response

Security incidents affecting customer data are investigated under Northstar's
incident response runbook. Confirmed data breaches affecting customer
personal data are disclosed to affected customers without undue delay and, in
any event, within 72 hours of confirmation, consistent with GDPR Article 33
notification timelines. This 72-hour commitment applies to *confirmed*
breaches; initial suspected incidents may take longer to confirm.

## 6. Employee Security Training

All Northstar employees complete security awareness training at hire and
annually thereafter. Engineering staff additionally complete secure
development training covering the OWASP Top 10.

## 7. Physical Security

Northstar does not operate its own data centers. All production
infrastructure runs on AWS, which maintains physical security controls
described in AWS's own SOC 2 report; Northstar's SOC 2 report references AWS
as a sub-service organization using the "carve-out" method.

## 8. Background Checks

Background checks are performed for all employees with access to production
systems or customer data prior to their start date, where permitted by local
law.

## 9. Exceptions

Any deviation from this policy requires documented CISO approval and a
defined remediation timeline. As of this policy's publication, one open
exception exists: the customer-facing MFA gap described in Section 2 of the
Technical Architecture Overview, tracked as security exception SEC-2024-014,
with no committed closure date.
