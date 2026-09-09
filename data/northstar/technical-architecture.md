# Northstar Fleet OS — Technical Architecture Overview

## 1. Infrastructure

Northstar Fleet OS runs on Amazon Web Services (AWS) in the us-east-1 region,
with a secondary standby environment in us-west-2 used for disaster recovery.
UK/EU customer data is stored in AWS eu-west-2 (London) to satisfy UK GDPR
data-residency commitments; telemetry and shipment data for UK/EU tenants does
not leave the eu-west-2 region except for anonymized product-analytics
aggregates.

## 2. Application Architecture

The platform is a service-oriented monolith transitioning incrementally to
microservices. As of the current architecture review, the following
components have been extracted into independently deployed services:

- Telemetry Ingestion Service (Go, deployed on Kubernetes)
- Route Optimization Service (Python, deployed on Kubernetes)
- Notification Service (Node.js, deployed on AWS Lambda)

The remaining core application (tenant management, scheduling, maintenance,
billing, the customer portal) runs as a Ruby on Rails monolith on AWS Elastic
Beanstalk. Full decomposition to microservices is targeted but not scheduled
for completion; no committed date exists for retiring the monolith.

## 3. Data Storage

- Primary relational data: PostgreSQL 15 (Amazon RDS Multi-AZ).
- Telemetry time-series data: Amazon Timestream.
- Object storage (documents, POD photos, exports): Amazon S3, encrypted at
  rest with AWS KMS-managed keys (SSE-KMS).
- Caching and session state: Redis (Amazon ElastiCache).

## 4. Authentication and Access Control

Customer users authenticate via username/password with mandatory multi-factor
authentication (MFA) for administrator roles; MFA is optional (not enforced)
for standard operator and dispatcher roles as of the current release.
Northstar does not currently support SAML-based single sign-on (SSO); this is
the single most requested enterprise feature and is on the roadmap for a
future release, with no committed ship date. OAuth 2.0 is used only for the
Connect API, not for interactive user login.

Role-based access control (RBAC) supports four built-in roles per tenant:
Administrator, Dispatcher, Driver, and Read-Only Viewer. Custom roles are not
currently supported.

## 5. Encryption

- Data in transit: TLS 1.2 or higher is enforced for all customer-facing
  endpoints. TLS 1.0 and 1.1 are disabled.
- Data at rest: All primary datastores (RDS, S3, ElastiCache snapshots) are
  encrypted using AWS-managed or customer-managed KMS keys.
- Field-level encryption is not used; sensitive fields (e.g., driver license
  numbers) rely on datastore-level encryption and RBAC rather than
  additional application-layer encryption.

## 6. Security Roadmap (Open Items)

The following security initiatives are approved but not yet complete as of
this document's publication:

1. ISO 27001 certification — target: within the next two fiscal years;
   pre-audit gap assessment is scheduled but not yet performed.
2. SAML/SSO support for enterprise customers — in product discovery, no
   engineering start date committed.
3. Mandatory MFA for all user roles (currently administrators only) — planned
   but not scheduled.
4. Customer-managed encryption keys (BYOK) for S3 and RDS — not planned; no
   customer commitment has been made for this capability.

## 7. Availability and Disaster Recovery

Northstar's production Recovery Point Objective (RPO) is 15 minutes and
Recovery Time Objective (RTO) is 4 hours, based on automated RDS snapshots and
cross-region replication to us-west-2. Failover to us-west-2 has been tested
in a tabletop exercise but has not been executed as a live failover drill in
production. UK/EU tenant data (eu-west-2) has a single-region deployment with
no cross-region DR replica at this time, because replicating outside the UK
region would conflict with the data-residency commitment described in
Section 1.

## 8. Monitoring and Incident Response

Application and infrastructure monitoring uses Datadog. On-call incident
response follows a documented runbook with a target acknowledgement time of
15 minutes for Severity 1 incidents. Incident postmortems are produced for all
Severity 1 and Severity 2 incidents and are available to affected customers
on request.
