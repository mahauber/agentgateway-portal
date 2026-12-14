\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif

SELECT 'CREATE ROLE focus_reader'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'focus_reader')
\gexec

ALTER ROLE focus_reader WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS;
SELECT format('ALTER ROLE focus_reader PASSWORD %L', :'password')
\gexec
ALTER ROLE focus_reader SET default_transaction_read_only = on;

GRANT USAGE ON SCHEMA :"schema" TO focus_reader;
GRANT SELECT ON :"schema".focus_v1_5, :"schema".focus_v1_4 TO focus_reader;
