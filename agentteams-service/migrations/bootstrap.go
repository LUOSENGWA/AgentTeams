package migrations

// No bootstrap namespace in R1: the res / ops / work / mem schemas are
// pre-created by the installer (54 号 §4.3 四 database；installer 预建).
// The kernel migration runner (internal/kernel/db) applies forward-only
// DDL inside the schemas only and never issues CREATE DATABASE.
//
// This file previously embedded a bootstrap/*.sql CREATE DATABASE set for
// the goose-based runner; that runner was replaced in R1-2 (O4). The
// accompanying 0001_bootstrap.sql is kept for reference and is NOT
// embedded or applied.
