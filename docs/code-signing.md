# Code signing policy

HND CloudDrive Full for Windows is applying for the SignPath Foundation program. Existing unsigned previews remain unsigned. Check the release notes and verify both the installer and the application before relying on a signature.

The following credit applies only to future releases signed through the program after acceptance.

> Free code signing provided by [SignPath.io](https://about.signpath.io/), certificate by [SignPath Foundation](https://signpath.org/).

## Responsibilities

[Hoang Ngoc Duy (@hduybr)](https://github.com/hduybr) maintains the source, reviews external contributions and manually approves each signing request. Contributors with repository or signing privileges must use MFA. Before approval, the maintainer checks the source commit, build logs, tests, dependencies, release version and artifact names. Report a suspected compromise using [SECURITY.md](../SECURITY.md).

## Scope and verification

Only HNDCloudDrive-Full.exe and its Inno Setup installer are candidates for signing. The application must be signed before packaging. Third-party binaries such as rclone and WinFsp must never be signed with the project's signing policy. The build checks the rclone archive and executable digests. Setup checks the pinned WinFsp download before installation.

Build from reviewed public source with GitHub Actions. Do not upload private OAuth configurations or account data. Verify the certificate chain, publisher, timestamp, product name and version on both outputs before publishing. Generate SHA256SUMS.txt from the final signed installer. Include a link to this policy in each signed release.

In Windows, open Properties and inspect Digital Signatures. For Foundation-signed builds, expect SignPath Foundation and a valid timestamp. Stop if the signature is missing or invalid on a release described as signed.

## Privacy

Read the [HND CloudDrive privacy policy](https://hduybr.github.io/HNDCloudDrive/privacy.html). The selected cloud providers process sign-in and file operations. GitHub handles update checks and release downloads, including dependency downloads. See [Google](https://policies.google.com/privacy), [Microsoft](https://privacy.microsoft.com/privacystatement), [Dropbox](https://www.dropbox.com/privacy) and [GitHub](https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement).
