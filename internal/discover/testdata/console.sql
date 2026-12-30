-- A small invented console for TestDatabase: only the tables and columns that
-- Read uses, with the types they have on the console.

CREATE TYPE function_number AS (type integer, seq integer, func integer);
CREATE TYPE mambanet_unique_id AS (man smallint, prod smallint, id smallint);

CREATE TABLE addresses (
  addr integer NOT NULL PRIMARY KEY,
  name character varying(32),
  id mambanet_unique_id NOT NULL,
  active boolean DEFAULT false NOT NULL,
  parent mambanet_unique_id NOT NULL,
  firm_major smallint
);
CREATE TABLE node_config (
  addr integer NOT NULL,
  object integer NOT NULL,
  func function_number NOT NULL,
  firm_major smallint DEFAULT 0 NOT NULL,
  label character varying(16),
  PRIMARY KEY (addr, object, firm_major)
);
CREATE TABLE templates (
  man_id smallint NOT NULL,
  prod_id smallint NOT NULL,
  firm_major smallint NOT NULL,
  number integer NOT NULL,
  sensor_type smallint NOT NULL,
  actuator_type smallint NOT NULL,
  PRIMARY KEY (man_id, prod_id, firm_major, number)
);
CREATE TABLE functions (
  func function_number NOT NULL,
  rcv_type smallint NOT NULL,
  xmt_type smallint NOT NULL,
  pos smallint NOT NULL,
  label character varying(16) DEFAULT 'No label' NOT NULL
);
CREATE TABLE global_config (level_reserve float NOT NULL);

INSERT INTO global_config VALUES (0);

INSERT INTO addresses (addr, name, id, active, parent, firm_major) VALUES
  (101, 'Fader one',        '(1,7,4001)',     true,  '(1,25,1)', 2),
  (102, 'Fader two',        '(1,7,4002)',     true,  '(1,25,1)', 1),
  (103, 'Fader high id',    '(1,7,-25536)',   true,  '(1,25,2)', 2), -- unique id 40000
  (104, 'Fader switched off', '(1,7,4004)',   false, '(1,25,1)', 2),
  (105, 'Fader elsewhere',  '(1,7,4005)',     true,  '(1,12,1)', 2),
  (106, 'Desk monitor',     '(1,8,4001)',     true,  '(1,25,1)', 2),
  (107, 'Desk meter',       '(1,26,4001)',    true,  '(1,25,1)', NULL),
  (108, 'Something else',   '(1,9,4001)',     true,  '(1,25,1)', 2),
  (201, 'Software fader',   '(1,1000,4001)',  false, '(1,1001,1)', 1), -- last seen with other firmware
  (202, '',                 '(1,1002,4001)',  true,  '(1,1001,1)', 2); -- no name of its own

INSERT INTO templates (man_id, prod_id, firm_major, number, sensor_type, actuator_type) VALUES
  (1, 7, 1, 1056, 3, 3), (1, 7, 2, 1056, 3, 3), (1, 1000, 2, 1056, 3, 3),
  (1, 7, 1, 1057, 3, 3), (1, 7, 2, 1057, 3, 3), (1, 1000, 2, 1057, 3, 3),
  (1, 1000, 2, 1058, 3, 3), (1, 1000, 2, 1059, 3, 3), (1, 1000, 2, 1060, 3, 3),
  (1, 8, 2, 1024, 3, 3), (1, 8, 2, 1025, 3, 3);

-- The same function has a row per data type; the lowest position that fits counts.
INSERT INTO functions (func, rcv_type, xmt_type, pos, label) VALUES
  ('(0,,1)', 2, 4, 1, 'Display'), ('(0,,1)', 3, 0, 3, 'Later'), ('(0,,1)', 3, 3, 2, 'PFL'),
  ('(0,,2)', 3, 3, 4, 'On'),
  ('(0,,3)', 3, 3, 5, DEFAULT),
  ('(2,,1)', 3, 3, 6, 'Dim');

INSERT INTO node_config (addr, object, func, firm_major, label) VALUES
  -- hardware fader one: other modules than its software panel
  (101, 1056, '(0,8,1)', 2, 'Hardware'),
  -- its software panel
  (201, 1056, '(0,0,1)', 2, NULL),
  (201, 1057, '(0,1,2)', 2, 'On air'),
  (201, 1058, '(0,2,3)', 2, NULL),
  (201, 1059, '(0,3,1)', 2, 'none'),
  (201, 1060, '(-1,0,0)', 2, 'Unused'),
  (201, 1056, '(0,20,1)', 1, 'Old'),
  -- hardware fader two has firmware 1, the rows of firmware 2 are leftovers
  (102, 1056, '(0,4,1)', 1, NULL),
  (102, 1057, '(0,5,2)', 1, NULL),
  (102, 1056, '(0,30,1)', 2, 'Leftover'),
  -- the software monitor only has rows for firmware 1, so it is not configured
  (106, 1024, '(2,0,1)', 2, NULL),
  (106, 1025, '(2,1,1)', 2, 'Studio dim'),
  (202, 1024, '(2,0,1)', 1, 'Old');
