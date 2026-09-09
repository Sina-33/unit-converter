# Northstar Technologies — Operational Procedures (Summary)

## 1. Customer Onboarding

New customer onboarding follows a standard four-week process: kickoff call
(week 1), data migration and vehicle/driver import (week 2), configuration
and integration setup (week 3), and go-live with hypercare support (week 4).
Enterprise customers with more than 100 vehicles typically require 6–8 weeks
due to additional integration and driver-training scope; this extended
timeline is not automatically reflected in sales quotes and should be
confirmed with Customer Success before contract signature for large fleets.

## 2. Change Management

Production changes follow a staged rollout: internal staging environment,
then a canary release to approximately 5% of tenants, then full rollout.
Database schema migrations are reviewed by a senior engineer and the
Reliability lead before deployment. Emergency hotfixes may bypass the canary
stage with VP Engineering approval, logged in the change-management system.

## 3. Backup and Restore

- Production PostgreSQL databases are backed up via automated daily
  snapshots with point-in-time recovery available for the preceding 7 days.
- Backup restoration has been tested in a non-production environment within
  the last two quarters.
- Customers cannot self-service restore individual records from backup;
  restoration requires a support request and is performed by the database
  reliability team, typically within 1 business day for non-emergency
  requests.

## 4. Capacity Planning

Infrastructure capacity is reviewed monthly against telemetry ingestion
volume and API request growth. The platform is provisioned with headroom
targeting 2x current peak load; a formal load test at 3x current peak load
was last performed prior to the most recent major holiday shipping season.

## 5. Vendor Offboarding

When a customer terminates service, their tenant is deactivated at contract
end and data is retained for 30 days per the Data Privacy Policy, Section 6,
then deleted, except where a customer has an active legal hold request.

## 6. Business Continuity

Northstar's primary production region (us-east-1) has documented failover
procedures to us-west-2, tested via tabletop exercise. A live, full-scale
failover drill has not yet been performed; this is tracked as an open item
alongside the disaster-recovery items in the Technical Architecture Overview,
Section 7.

## 7. Change Notification to Customers

Material changes to the platform that affect existing functionality are
communicated to customers at least 30 days in advance via email and the
in-app changelog. Security patches and minor bug fixes are not subject to
advance notice.
