-- The password chosen with a code is applied only when that code is verified.
alter table otp_codes add column password_hash text;
