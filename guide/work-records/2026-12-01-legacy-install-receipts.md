# Older skill installations and upstream file checks

Task ID ARKISM-SKILL-INSTALL-RECEIPTS. Previously imported versions may have a local source path but no GitHub origin. Host inventory now reads bounded regular installation receipts and SKILL.md files inside configured skill folders. It sends the path, content digest, public repository, pinned commit and upstream file to an engine that advertises the receipt field. A later inventory can clear removed installations.

The detail view uses an installation record only when the selected version matches its file path and digest. A conflicting installation record is ignored. The immutable version keeps its own import metadata. File comparisons use the selected upstream SKILL.md on the default branch.

Tests exercise invalid paths, size limits, unchanged hashes, conflicting receipts, report persistence and clearing. A separate Chromium session read an existing active skill from a running store. Injecting just the new host inventory field from the actual local receipt showed its public repository, commit and upstream path automatically. The live GitHub file matched. This test did not replace the installed engine or persist a synthetic inventory report.
