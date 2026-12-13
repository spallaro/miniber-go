# Security Policy

## Supported versions

Security fixes go into the latest release only. Please update to the latest version of
`github.com/spallaro/miniber-go/v4` before reporting an issue. MiniBer for Go has the version number
of [MiniBer](https://github.com/spallaro/MiniBer) for .NET and for JavaScript and TypeScript.

## Reporting a vulnerability

Please do not open a public issue for a security problem. Report it privately through
[GitHub private vulnerability reporting](https://github.com/spallaro/miniber-go/security/advisories/new) instead.
If the problem is in the .NET or in the JavaScript library too, say so: one report is enough.

Please include the affected version, what an attacker can do, and the data or the ASN.1 module that
shows it, with the options given to the library. You will get an answer within a few days.

MiniBer reads data and ASN.1 modules that may come from the outside. A security problem is, for
example, data or a module that makes the library never return, panic, take memory or time out of
proportion to its size beyond the limits it was given, or fail with something other than the errors
the documentation names. Data accepted with `RequireDER` or `RequireCER` that is not valid DER or
CER is one too, as the rules are there to refuse it.

By default the number of nodes of decoded data is not limited: for data from the outside, limit its
size or set `MaxNodes` in a `miniber.Decoder`, as the
[guide](https://github.com/spallaro/MiniBer/wiki/Untrusted-data-and-errors) says. That is how the
library works, not a vulnerability.

## Published advisories

The [security advisories](https://github.com/spallaro/miniber-go/security/advisories) list the
vulnerabilities fixed so far, with the affected and the fixed versions.
