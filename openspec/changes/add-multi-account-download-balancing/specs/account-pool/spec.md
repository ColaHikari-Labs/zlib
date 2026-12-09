# Spec Delta

## Purpose

Lets a user keep several signed-in Z-Library accounts and download from whichever account still has daily quota, so a per-account download cap no longer blocks the library.

## ADDED Requirements

### Requirement: Multiple accounts are saved
The system SHALL keep every signed-in account in the saved session, with one of them marked active, and SHALL keep a session file written by an earlier version usable as a single active account.

#### Scenario: A second login is added
- **WHEN** the user signs in while another account is already saved
- **THEN** both accounts remain saved, and the account just signed in becomes active

#### Scenario: The same account signs in again
- **WHEN** the user signs in with an account already in the saved session
- **THEN** its cookies and domain are replaced in place, and no duplicate entry is added

#### Scenario: An existing single-account session loads
- **WHEN** the saved session file has no account list
- **THEN** its cookies and domain are used as the only account, without an error or a rewrite

### Requirement: Accounts are managed from the CLI
The system SHALL provide commands to list saved accounts, add an account, remove an account by label, and make an account active.

#### Scenario: Listing accounts
- **WHEN** the user lists accounts
- **THEN** each account is shown by label and email with its remaining daily downloads, and the active account is marked

#### Scenario: Label collision
- **WHEN** a login or an explicit label matches an account already saved
- **THEN** that account is updated instead of duplicated

#### Scenario: Removing the active account
- **WHEN** the active account is removed and other accounts remain
- **THEN** the most recently used remaining account becomes active

#### Scenario: Removing the last account
- **WHEN** the last saved account is removed
- **THEN** the saved session is gone and later commands report that the user is not logged in

### Requirement: Downloads use the account with the most quota
The system SHALL choose, for each download, an account whose remaining daily downloads are greater than zero, preferring the account with the most remaining downloads and breaking ties in round-robin order. An account whose remaining quota is unknown SHALL be queried before it is used.

#### Scenario: One account has more quota
- **WHEN** two accounts are saved and one has more remaining downloads
- **THEN** the download uses that account

#### Scenario: Equal remaining quota
- **WHEN** saved accounts have equal remaining downloads
- **THEN** the download and the following download use them in turn

#### Scenario: Quota unknown
- **WHEN** an account has not been queried in this run and has remaining quota
- **THEN** the system queries its profile before downloading with it

#### Scenario: One account is pinned
- **WHEN** the user names an account for a download
- **THEN** only that account is used, and its quota is not balanced against the others

### Requirement: A download rotates accounts on quota or session failure
When an account rejects a download because its daily limit is reached, or answers that the session expired, the system SHALL retry the download with the next eligible account, at most once per saved account, and SHALL report the first failure when no account can serve it.

#### Scenario: Daily limit reached
- **WHEN** the chosen account refuses a download with a daily-limit rejection and another account has quota
- **THEN** the download is retried with that other account and reported as successful

#### Scenario: Expired session
- **WHEN** the chosen account answers that its session expired and another account is saved
- **THEN** the download is retried with another account, and the expired account is reported so the user can sign in again

#### Scenario: No account has quota
- **WHEN** every saved account has reached its daily limit
- **THEN** the download fails with a message stating that no account has remaining downloads, naming the saved accounts

### Requirement: Single-account sessions behave as before
With one saved account, the system SHALL behave as it does today: downloads use that account, and commands that are not downloads keep using the active account.

#### Scenario: One account saved
- **WHEN** a download runs with a single saved account
- **THEN** it uses that account without a quota probe or failover
