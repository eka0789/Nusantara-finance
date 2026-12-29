-- Runs once when the local PostgreSQL volume is first initialized.
-- Integration tests refuse to run unless the database name ends in _test.
CREATE DATABASE nusantara_finance_test;
