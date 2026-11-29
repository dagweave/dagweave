-- A webhook trigger authenticates by bearer secret or by HMAC signature and never
-- by both, and the only thing saying so was three ifs in api/triggers.go agreeing:
-- a signed create skips the secret, ?rotateSecret=1 is a 400 on a signed trigger,
-- and the edit that signs one blanks its hash. Delete any one of them and the row
-- ADR 0043 spent a migration clearing is back, because the store writes what it is
-- handed and says nothing. That ADR answers its own residual risk by saying the
-- hazard goes when the state goes, which holds only while the state stays gone,
-- and nothing was keeping it gone. ADR 0044 is the precedent for where that
-- belongs: the rule worth having is the one the storage layer can refuse.
-- Nothing observable changes today. 0021 cleared the rows that carried both, no
-- path writes another, and the previous release cannot either, so it still boots
-- against this (ADR 0009 section 6). Both columns are NOT NULL DEFAULT '', so the
-- predicate is never NULL and no row passes by being unknown.
ALTER TABLE triggers ADD CONSTRAINT triggers_one_credential
    CHECK (signing_key = '' OR secret_hash = '');
