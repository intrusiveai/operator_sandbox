# Prepare release notes

GitHub generates a draft from merged PRs. `.github/release.yml` groups those PRs
by label. Maintainers review the draft for user-visible behavior and upgrade
requirements before publication. This procedure generates text without creating
a release, moving a tag, or publishing a catalog entry.

## 1. Label each PR before merging

Use a descriptive PR title and apply the appropriate label to the PR itself:

| Label | Category |
| --- | --- |
| `breaking-change` | Breaking changes; explain the required upgrade or migration |
| `enhancement` | New features |
| `bug` | Fixes |
| `dependencies` | Dependency updates |
| `documentation` | Documentation |
| No matching label | Other changes |

Categories are ordered with breaking changes first. Keep the catch-all category
so unlabeled changes are not silently omitted. Do not exclude an author or bot:
dependency updates and fixes still need review.

The `release-notes:skip` label excludes a PR. Use it only after reviewing that the
PR has no user-facing release impact, or for a promotion-only candidate-to-main PR
whose component PRs already describe the changes. This initial release-note setup
may use the label. A contract or upgrade requirement must not be hidden with it.

Existing repositories have `bug`, `enhancement`, `dependencies`, and `documentation`.
For a new repository, create any missing labels. The additional labels can be
created once with:

```sh
gh label create breaking-change --repo intrusiveai/operator_sandbox \
  --color B60205 --description 'Incompatible change requiring upgrade guidance'
gh label create release-notes:skip --repo intrusiveai/operator_sandbox \
  --color EDEDED --description 'Reviewed internal change or promotion-only PR; exclude from release notes'
```

Do not use `--force` to overwrite existing label settings.

## 2. Select the release range explicitly

1. Merge the release-note configuration and intended feature/fix PRs into the
   candidate branch.
2. Select the intended release tag and the exact reviewed candidate commit.
3. Select the previous **stable** release tag for this release line. Do not use
   the latest candidate tag as the baseline: that can omit this release's work.
4. If the target tag already exists, verify that it points to the intended source.
   GitHub ignores `target_commitish` for an existing tag. Never move a stable tag
   to generate notes. For a first release, omit `previous_tag_name` and review the
   complete initial scope.

## 3. Generate a local draft

Replace these example values with the reviewed release inputs. Keep temporary
drafts outside the checkout:

```sh
notes_dir=$(mktemp -d)
release_tag=v0.1.6
previous_tag=v0.1.5
release_commit=REPLACE_WITH_REVIEWED_COMMIT_SHA

gh api --method POST repos/intrusiveai/operator_sandbox/releases/generate-notes \
  -f tag_name="$release_tag" \
  -f target_commitish="$release_commit" \
  -f previous_tag_name="$previous_tag" \
  -f configuration_file_path=.github/release.yml \
  --jq '.body' > "$notes_dir/$release_tag.generated.md"
```

The authenticated identity needs repository Contents write permission. An Actions
job that invokes this API needs job-scoped `contents: write`; adding this category
file does not require broader permissions for verification jobs. The API returns
text without saving a GitHub Release. The GitHub release editor's **Generate
release notes** button is an alternative; choose the same previous tag explicitly.

## 4. Review and deliver the final text

1. Check the commit range and merged PRs, including direct commits and excluded
   PRs. GitHub's generated PR list is a starting point, not proof of completeness.
2. Explain what users gain, which defects are fixed, and any required migration or
   matching-component update. Remove internal noise and private-only references.
3. Save the reviewed nonempty UTF-8 Markdown as `<version>.md`, separate from the
   generated draft. Use that same reviewed file for GitHub and catalog publication.
4. Preserve qualified artifact identities and all existing release gates. Notes do
   not establish qualification.

The current host publisher stores machine-readable promotion metadata in the
GitHub Release body. Do **not** replace that body manually with the draft or use
`gh release edit --notes-file` against a managed candidate. GitHub draft generation
is independent of publisher integration. Stable publication with notes requires a
notes-capable local publisher and host workflow that preserve this metadata while
submitting the reviewed file. Follow the releases skill's publication procedure;
do not treat this prerequisite configuration as catalog notes support.

References: [GitHub category configuration](https://docs.github.com/en/repositories/releasing-projects-on-github/automatically-generated-release-notes)
and [generate-notes API](https://docs.github.com/en/rest/releases/releases#generate-release-notes-content-for-a-release).
