-- Sample data of the self-service templates (SQLite). Load it with:
--   sqlite3 /var/lib/dpbx/selfservice.db < sample.sql
-- The phone numbers are in E.164 form. The queries also accept a number
-- that the caller keys with no "+".

CREATE TABLE accounts (
  phone TEXT PRIMARY KEY, account TEXT UNIQUE, name TEXT, pin TEXT, totp TEXT,
  balance TEXT, last_payment TEXT, last_payment_date TEXT, zip TEXT
);
INSERT INTO accounts VALUES
  ('+15551230000', '1001', 'Ada Lovelace', '4321', 'JBSWY3DPEHPK3PXP', '42.50', '20.00', 'December 1', '62701'),
  ('+15559870000', '1002', 'Charles Babbage', '8765', 'KRSXG5CTMVRXEZLU', '0.00', '75.25', 'November 28', '62702');

CREATE TABLE orders (id TEXT PRIMARY KEY, phone TEXT, status TEXT, eta TEXT);
INSERT INTO orders VALUES
  ('5001', '+15551230000', 'shipped', 'January 8'),
  ('5002', '+15559870000', 'in preparation', NULL);

CREATE TABLE tickets (id TEXT PRIMARY KEY, phone TEXT, status TEXT, eta TEXT);
INSERT INTO tickets VALUES ('7001', '+15551230000', 'waiting for a technician', 'January 6');

CREATE TABLE appointments (id TEXT PRIMARY KEY, phone TEXT, at TEXT, with_whom TEXT, status TEXT);
INSERT INTO appointments VALUES ('a1', '+15551230000', 'Monday, January 11 at 10 AM', 'Doctor Grace Hopper', 'booked');

CREATE TABLE slots (id TEXT PRIMARY KEY, n INTEGER, label TEXT, phone TEXT, taken INTEGER DEFAULT 0);
INSERT INTO slots (id, n, label) VALUES
  ('s1', 1, 'Tuesday at 9 AM'), ('s2', 2, 'Tuesday at 2 PM'), ('s3', 3, 'Wednesday at 11 AM');

CREATE TABLE locations (zip TEXT PRIMARY KEY, name TEXT, address TEXT, hours TEXT);
INSERT INTO locations VALUES
  ('62701', 'Springfield Downtown', '100 Main Street', 'Monday to Friday, 8 AM to 6 PM'),
  ('62702', 'Springfield North', '42 Oak Avenue', 'Monday to Saturday, 9 AM to 5 PM');

CREATE TABLE outages (zip TEXT PRIMARY KEY, notice TEXT, active INTEGER);
INSERT INTO outages VALUES
  ('62702', 'There is a service outage in your area. We expect service again by 6 PM.', 1);

CREATE TABLE callbacks (number TEXT, queue TEXT, requested TEXT DEFAULT CURRENT_TIMESTAMP);
