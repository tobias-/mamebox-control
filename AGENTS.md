# Go firmware development

Based on SourceForgery/template-golang. MAMEbox boots on an ARMv6 Pi Zero without an OS.

## Dependencies

- Prefer the latest stable dependencies. Keep the TamaGo module and compiler versions aligned.
- Keep the firmware entry point in cmd/mamebox and host-side boot image creation in cmd/mkimage. Do not initialize any header pin as an output.
- Keep the gameplay polling loop allocation-free. Test rollover, simultaneous changes and releases before adjusting reports or debounce.

## Before pushing

- Run make tools if needed and put the Go binary directory on PATH.
- Run make check for formatting, module tidiness, vet, lint, race tests with coverage, cross-compilation and dependency checks. Report any checks you could not run.
- Review changes for credentials, private data and unintended changes. Keep generated binaries and archives out of Git.

## CI and releases

- Keep workflows under .github/workflows/ and scripts under .github/scripts/.
- Rehearse packaging with make release VERSION=v1.2.3. Verify checksums and the packaged version.
- Distinguish host tests, emulation, cross-compilation and verification on physical hardware.
- Leave merging, tagging and publishing to the maintainer unless explicitly requested.
