# Northstar Fleet OS — Product Documentation

## 1. Platform Overview

Northstar Fleet OS is a multi-tenant SaaS platform. Each customer organization
operates in a logically isolated tenant with its own vehicles, drivers, routes
and users. Tenant isolation is enforced at the application and database layer;
Northstar does not offer single-tenant (dedicated infrastructure) deployments
at this time.

## 2. Core Modules

### 2.1 Telemetry Ingestion

Vehicle telemetry (GPS position, speed, engine diagnostics, fuel level) is
collected from onboard hardware units (OBD-II dongles or integrated
telematics devices from three certified hardware partners: Geotab,
Samsara-compatible devices, and Northstar's own NS-100 unit) and transmitted
to the platform over cellular data at a default interval of 30 seconds.
Telemetry data is retained at full resolution for 13 months and then
aggregated to hourly summaries for long-term storage (7 years).

### 2.2 Route Optimization

The route optimization engine computes delivery sequences using a
constraint-based solver that accounts for delivery time windows, vehicle
capacity, driver hours-of-service (HOS) limits, and known road restrictions.
Route recalculation is triggered automatically when a stop is added, cancelled
or delayed by more than 15 minutes.

### 2.3 Driver Scheduling

Driver schedules are built against configurable shift templates. The platform
tracks Hours of Service (HOS) consumption per driver in accordance with
United States Federal Motor Carrier Safety Administration (FMCSA) rules for
US customers, and applicable UK/EU drivers' hours rules for UK customers.
Northstar Fleet OS does not currently support Canadian HOS regulations; this
is an acknowledged product gap for prospective Canadian customers.

### 2.4 Maintenance Tracking

Preventive maintenance schedules can be defined per vehicle class (mileage-
based, engine-hours-based, or calendar-based). The platform generates
maintenance alerts but does not integrate directly with third-party fleet
maintenance management systems; maintenance records must be entered manually
or imported via CSV.

### 2.5 Customer Delivery Tracking Portal

A white-labelled tracking portal allows a fleet operator's own customers to
view estimated arrival times for a shipment via a shareable link. The portal
does not require the end customer to create an account.

## 3. Northstar Connect API

The Connect API is a REST API secured with OAuth 2.0 client-credentials
grants. It exposes read access to shipment status, vehicle location, and
delivery proof-of-delivery (POD) records, and write access for creating and
updating shipments. Rate limits are 600 requests per minute per API client by
default, adjustable on request for enterprise integration partners. The
Connect API is documented separately in the Connect API Reference (not
included in this knowledge base export).

## 4. Data Export

Customers may export their own data (shipments, vehicles, drivers, telemetry
summaries) at any time in CSV or JSON format through the platform UI or the
Connect API. Full telemetry-resolution data (sub-hourly) is not available
through the self-service export; a data-export request to Northstar Support
is required for full-resolution historical telemetry.

## 5. Supported Integrations

- Transportation Management Systems: McLeod Software, Trimble TMS (via
  Connect API, both currently in production with at least one customer each).
- Fuel card providers: WEX, Comdata (read-only transaction import).
- Accounting: QuickBooks Online export (CSV-based, not a live sync).

Northstar Fleet OS does **not** currently integrate with SAP TM, Oracle
Transportation Management, or Manhattan Associates TMS. Integration requests
for these systems are tracked on the product roadmap but are not committed to
a release.
