# Northstar Technologies — Service Level Agreement (Enterprise Support Addendum)

**Applicability:** This Service Level Agreement (SLA) applies only to
Enterprise plan customers who have separately purchased the Enterprise
Support Addendum described in the Pricing Guidelines, Section 2. It is not
part of the standard Master Services Agreement and does not apply to
Starter or Professional plan customers, or to Enterprise customers who have
not purchased the addendum.

## 1. Uptime Commitment

Northstar commits to 99.9% monthly uptime for the Northstar Fleet OS core
platform (excluding the Connect API and Northstar Analytics, which are
covered under separate, lower commitments below) for customers under this
addendum.

- Core platform: 99.9% monthly uptime
- Northstar Connect API: 99.5% monthly uptime
- Northstar Analytics: 99.0% monthly uptime (best-effort beyond this figure)

## 2. Service Credits

| Monthly Uptime | Service Credit (% of monthly fees) |
|---|---|
| Below 99.9% but at or above 99.5% | 5% |
| Below 99.5% but at or above 99.0% | 10% |
| Below 99.0% | 25% |

Service credits are the customer's sole and exclusive remedy for failure to
meet the uptime commitment. Credits must be requested in writing within 30
days of the end of the affected month.

## 3. Exclusions

The uptime commitment does not apply to unavailability caused by: scheduled
maintenance performed per the Support Policy, Section 5; customer-caused
outages (e.g., misconfiguration of Connect API integrations); force majeure
events; or issues attributable to third-party services outside Northstar's
control (e.g., a customer's own network, or the customer's chosen telematics
hardware vendor).

## 4. Support Response Commitments

For customers under this addendum, the Severity 1 and Severity 2 response
targets in the Support Policy (Section 2) become binding commitments rather
than targets, with service credits of 5% of monthly fees per hour of missed
Severity 1 response, capped at 50% of monthly fees in a single month.

## 5. Reporting

Uptime is measured and reported monthly via the customer's Enterprise
dashboard, based on Northstar's own monitoring (Datadog synthetic checks
against the customer-facing application). Uptime is calculated exclusive of
the maintenance windows and exclusions in Section 3.

## 6. No Data-Loss Guarantee

This SLA addresses availability only. It does not separately warrant a
Recovery Point Objective (RPO) or Recovery Time Objective (RTO); those
figures (15 minutes and 4 hours respectively, per the Technical Architecture
Overview, Section 7) are operational targets, not contractual commitments
under this SLA.
