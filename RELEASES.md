# What to know before you update

## 0.3.0

**trib now deletes branches that landed.** An hour after `trib watch -land` lands work, it deletes
the branch on the remote. That is on by default, and the first time it also goes for branches
that landed before you updated. Main keeps all of their commits.

Run `trib cleanup -dry-run` with the new version first. It shows what would go and deletes
nothing. To keep the branches, put
`cleanup: never` in `trib.yaml` before you update, together with `optional: [cleanup]`, because
the version that you run now doesn't know that setting. `cleanup: 7d` keeps them for a week. See
[Branches that landed](https://github.com/jonnii/trib#branches-that-landed).
