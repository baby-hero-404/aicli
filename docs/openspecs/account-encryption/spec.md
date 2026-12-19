# Encryption at rest for `account/filestore` (v0.4, was non-goal N3)

**Status:** decided by the maintainer on 2026-12-19: passphrase key (no keyring), on when a passphrase is given, existing plaintext stores upgrade in place.

## Goal

A record file in the account store is unreadable to a backup, a disk snapshot or another process that does not have the passphrase. Same-user processes that can read the passphrase file or this process's memory are out of scope.

## Decisions

| # | Decision |
| --- | --- |
| E1 | **AES-256-GCM** from the Go standard library. The key comes from the passphrase with **PBKDF2-HMAC-SHA256** (`crypto/pbkdf2`, 600 000 iterations) and a random 16-byte store salt. No new dependency. |
| E2 | The salt and KDF parameters live in `<dir>/.aicli-store` (mode `0600`, JSON `{"version":1,"kdf":"pbkdf2-sha256","iterations":600000,"salt":"<base64>","check":"<base64>"}`; `check` is a known text sealed with the key), created with `O_EXCL` on first encrypted write. The key is derived once when the store is opened, not per record. |
| E3 | An encrypted record file is `AICLIENC1\n` + 12-byte random nonce + ciphertext. Additional authenticated data is the account ID, so a record copied to another file name fails to open. A new nonce is used on every write. |
| E4 | The passphrase is read from the file named by `AICLI_ACCOUNT_PASSPHRASE_FILE` (a regular file, not a symlink, mode with no group/other bits, at most 1 KiB, one trailing newline removed). Never from an argument or the environment value itself. Unset: no encryption, as before. |
| E5 | With a passphrase, every write is encrypted. A plaintext record is still read and is rewritten encrypted at its next change. `aicli-auth encrypt` rewrites all records now. |
| E6 | Without a passphrase, an encrypted record gives `ErrEncrypted` ("passphrase required") for the whole operation. With a wrong passphrase it gives `ErrWrongPassphrase`. Both are decided by the key check, before any record is judged. Neither marks a record `corrupt`, quarantines an account or overwrites a record. |
| E7 | Not covered: the passphrase file itself, memory, `--auth-dir`/`-credentials` directories, vendor login files on the host, run output. Losing the passphrase loses the credentials; accounts must be logged in again. |

## Scenarios

1. **New encrypted store.** `New` with a passphrase, `Put` a record with a login file: the file on disk starts with `AICLIENC1\n`, the secret text is not in it, `Get` returns the login.
2. **Wrong passphrase.** Reopen with another passphrase: `Get`/`List` return `ErrWrongPassphrase`; the file is byte-for-byte unchanged.
3. **No passphrase.** Reopen without one: `ErrEncrypted`; unchanged.
4. **Upgrade.** A plaintext store opened with a passphrase still lists and leases; after a `Release` the touched record is encrypted, the others are not until `Seal`. `Seal` encrypts all and a second `Seal` changes nothing observable.
5. **Binding to the name.** Copy `a.json` to `b.json` and edit the ID: opening `b` fails as `ErrWrongPassphrase`-class authentication failure, not as a success.
6. **Tampering.** With the right passphrase, flip one ciphertext byte: the record is listed `corrupt` (not a wrong-passphrase error), and `Remove --force`/`Put` replace can recover it.
7. **Concurrent first write.** Two stores created at once in an empty directory agree on one salt.
8. **Passphrase file checks.** A group-readable file, a symlink, an empty file and an oversized file are refused with a message naming the problem, not the content.
9. **`aicli-auth`.** `encrypt` on a plaintext store with the file set encrypts every record and `list` still works; `encrypt` without the file exits 2.
10. **Redaction.** No error message contains the passphrase or any credential byte.

## Done when

`make verify` passes, the scenarios above have tests, `docs/accounts.md` states what is and is not protected, and N3 in the proposal points here.
