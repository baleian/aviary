-- Creates the user of Aviary's Supervisors and its schema, in the database
-- that Agent Substrate uses. Run it once, as a user that may create roles,
-- after Substrate's files/substrate-setup.sql, with the user's name and
-- password:
--
--   psql --set=ON_ERROR_STOP=1 --set=aviary_user=aviary \
--       --set=aviary_password=... --file=aviary-setup.sql
--
-- The Supervisors keep their tables in the schema named as their user, which
-- PostgreSQL's default search path selects.

CREATE ROLE :"aviary_user" LOGIN PASSWORD :'aviary_password';
CREATE SCHEMA :"aviary_user" AUTHORIZATION :"aviary_user";
