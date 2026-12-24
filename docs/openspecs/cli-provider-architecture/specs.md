# Expected behavior: CLI provider architecture

Status: pending approval

These are the acceptance criteria. Each one names the check that decides it.

## Scenario: The default providers come from the profiles
**When:** `aicli.BuiltinProviders()` is called
**Then:** it returns `claude`, `codex` and `agy` with the profiles they have today, and an empty text profile for `agy`, which has none that is free of tools. A test compares the exact result.

## Scenario: The host still decides
**When:** a host passes its own `Config.Providers`, or `aicli-run` reads a configuration with one provider
**Then:** only those are used. The existing tests of `aicli-run` pass unchanged.

## Scenario: The architecture test knows a new CLI by itself
**When:** an adapter is added to `cli/builtin`
**Then:** its name is forbidden in the core packages and its own sub-packages may import each other, without an edit in `cli/archtest`.

## Scenario: Every built-in adapter passes the same checks
**When:** the shared provider test runs over `cli/builtin.Adapters()`
**Then:** for each adapter it finds at least one profile, a version read from sample output, a decoder where the profile streams, a pinned version where the profile is free of tools, a display name, bare host names of the sign-in page where there is a login command, login files inside the state directories, and evidence that is empty for an unknown version.

## Scenario: A pinned version is raised
**When:** the pin of one no-tools profile changes in the profile and the Dockerfile
**Then:** only the tests about recorded versions fail until the evidence is added. Tests about running, mounting or logging do not name a version.

## Scenario: A page offers the sign-in of a CLI
**When:** a page calls `GET /providers` on a server with the login terminal
**Then:** each provider has the name to show, the command that signs in, and the hosts of its sign-in page. The page has no list of its own. Without the terminal, command and hosts are empty.

## Failure scenario: The terminal prints a link to another host
**When:** the output has a link that is not `https`, has a port or a user name, or is on a host the provider does not declare, even one of another CLI
**Then:** the page offers no link.

## Scenario: agy is installed from declared data
**When:** `aicli-tools install agy latest` runs
**Then:** the addresses and the file name come from the `agy` adapter, the checksum is checked, and `agy --version` reports the installed version.

## Failure scenario: Two CLIs declare the same profile
**When:** the registry is built
**Then:** it fails with the profile and both CLIs named, and no profile can be looked up. Covered by `TestMerge` in `cli/profileset`.

## Failure scenario: The image and the profile name different versions
**When:** the Dockerfile installs a version other than the pinned one
**Then:** a test fails and names both versions.

## Failure scenario: The release manifest points somewhere else
**When:** the address in the manifest does not start with the declared download address
**Then:** nothing is downloaded and the installation fails.

## Failure scenario: An installer description is unsafe
**When:** a `ToolSpec` has an address without `https`, no download address, or a file name with a path in it
**Then:** `Validate` refuses it before a container starts.

## Rules
- An adapter describes an installation with data only, never with a script.
- `toolchain` holds no name, address or file name of a CLI. The architecture test also finds a CLI's name inside a longer string there.
- No list of built-in CLIs is written out in Go code outside `cli/builtin` and `cli/profileset`, except as the expected value of a test in the example's simulated data, and in the mock CLIs of `aiclimock`.
