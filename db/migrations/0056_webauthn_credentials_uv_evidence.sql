-- The impersonation step-up (ADR 0075 section 3) picks out the caller's passkeys by
-- reading userVerified off the serialized credential, and that flag records what an
-- authenticator chose to do when nobody asked it for anything: registration never
-- sent authenticatorSelection, so the browser read the requirement as "preferred".
-- The flag is not even stable. A successful assertion rewrites the whole serialized
-- record, so it says what the LAST ceremony did, and an ordinary passkey login (which
-- asks for no verification either) turns it false on a key that verified its holder
-- at registration. This column is written once, at registration, and never rewritten.
-- Registration now demands user verification, so every row written from here on says
-- 'required' and means it: the library refuses the credential when the bit is clear.
-- The rows that exist now cannot make that claim, and the backfill gives them
-- 'observed' instead of nothing. That flag is what the route has read since ADR 0075,
-- freezing it here stops the login path moving it, and refusing the superadmins who
-- pass the step-up today would buy no security: the gate is the UV-required assertion,
-- which is unchanged, and this column only decides who is worth challenging. Empty on
-- a fresh install, since there are no rows. See ADR 0095, and ADR 0009.
ALTER TABLE webauthn_credentials ADD COLUMN IF NOT EXISTS uv_evidence TEXT NOT NULL DEFAULT '';

UPDATE webauthn_credentials SET uv_evidence = 'observed'
 WHERE uv_evidence = ''
   AND coalesce((credential::jsonb -> 'flags' ->> 'userVerified')::boolean, false);
