# Backend Development Guidelines

> Best practices for backend development in this project.

---

## Overview

This directory contains guidelines for backend development. Fill in each file with your project's specific conventions.

---

## Guidelines Index

| Guide | Description | Status |
|-------|-------------|--------|
| [Directory Structure](./directory-structure.md) | Module organization and file layout | Filled |
| [Database Guidelines](./database-guidelines.md) | SQLite, migrations, revision bump + batch idempotency invariants | Filled |
| [Business Backups](./business-backups.md) | Encrypted export, identity continuity, exclusive restore and rollback | Filled |
| [Error Handling](./error-handling.md) | Error envelope, validation matrix, auth boundary, secrets | Filled |
| [Node Protocol Settings](./node-protocol-settings.md) | Reality generation, protocol validation, settings patch semantics | Filled |
| [Routing Rulesets](./routing-rulesets.md) | Exit-type enum, projection-table invariants, reject render shape | Filled |
| [Detection Guidelines](./detection-guidelines.md) | Agent-executed detection framework: run lifecycle, epoch protocol, snapshot upserts | Filled |
| [Telemetry & Visit Guidelines](./telemetry-visits-guidelines.md) | Visit traffic contract, close-time visit generation, kernel tracker retirement lifecycle, read-time service labels for IP destinations | Filled |
| [Quality Guidelines](./quality-guidelines.md) | Code standards, forbidden patterns, validation commands | Filled |
| [Deploy Guidelines](./deploy-guidelines.md) | Docker/systemd, first-run administrator setup, upgrades and secrets | Filled |
| [Logging Guidelines](./logging-guidelines.md) | Structured logging, log levels | To fill |

---

## How to Fill These Guidelines

For each guideline file:

1. Document your project's **actual conventions** (not ideals)
2. Include **code examples** from your codebase
3. List **forbidden patterns** and why
4. Add **common mistakes** your team has made

The goal is to help AI assistants and new team members understand how YOUR project works.

---

**Language**: All documentation should be written in **English**.
