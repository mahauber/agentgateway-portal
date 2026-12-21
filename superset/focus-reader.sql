\set ON_ERROR_STOP on
\if :{?schema}
\else
\set schema public
\endif
\if :{?connection_limit}
\else
\set connection_limit 10
\endif
\if :{?statement_timeout}
\else
\set statement_timeout 60s
\endif
\if :{?currency}
\else
\set currency USD
\endif

SELECT 'CREATE ROLE focus_reader'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'focus_reader')
\gexec

ALTER ROLE focus_reader WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS;
SELECT format('ALTER ROLE focus_reader PASSWORD %L', :'password')
\gexec
SELECT format('ALTER ROLE focus_reader CONNECTION LIMIT %s', :'connection_limit'::integer)
\gexec
ALTER ROLE focus_reader SET default_transaction_read_only = on;
SELECT format('ALTER ROLE focus_reader SET statement_timeout = %L', :'statement_timeout')
\gexec
SELECT format('ALTER ROLE focus_reader SET agentgateway_portal.billing_currency = %L', :'currency')
\gexec

GRANT USAGE ON SCHEMA :"schema" TO focus_reader;
GRANT SELECT ON :"schema".focus_v1_5, :"schema".focus_v1_4, :"schema".usage_monthly TO focus_reader;
