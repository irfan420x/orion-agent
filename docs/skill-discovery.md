# ORION skill discovery

Source [irfan420x/orion-agent-skills](https://github.com/irfan420x/orion-agent-skills/tree/612f9c786c2cc50f502fb0da2cf013061ced1c4b) at commit `612f9c786c2cc50f502fb0da2cf013061ced1c4b`. This version has 53 skills across 10 groups. The installer extracts the complete pinned Git archive, including the license, scripts and references. It never runs those scripts. Keep the installed tree private and inspect scripts before use. The registry verifies SKILL.md digests on load. Companion files are not rehashed at runtime.

## Installation

Run from this Go module with Python 3.12+ and a clone containing the pinned commit. For an alternate data directory, pass `--data-dir` to the installer. An existing pack is left intact.

```sh
git clone https://github.com/irfan420x/orion-agent-skills.git ~/orion-agent-skills
go build -o ./bin/ ./cmd/orion ./cmd/oriond
python3 tools/test-skill-pack.py ./bin/orion ~/orion-agent-skills
python3 tools/install-skill-pack.py ~/orion-agent-skills
./bin/orion skills
```

The daemon needs this build to discover the nested pack. Restart once when upgrading from a pre-discovery binary. Afterward a registry reload picks up changes. The installer stages outside the final pack directory and refuses overwrites. To roll back the pack, move the entire `orion-agent-skills` folder out of the skills directory and reload. Ordinary user markdown files with matching names take precedence.

## Model behavior

With a pack installed, the system section carries the count, ten group labels, discovery guidance and trust rules. The real 67-entry fixture measured 116 tokens with Orion’s CountTokens. That figure excludes tool definitions, user content and tool responses. The registry validates and caches the files locally at startup. Discovery is model-directed. It needs no embedding service or separate routing model.

- `{"action":"search","name":"android compose"}` finds all keywords across names, groups and descriptions. Common Bengali keywords are mapped locally. Translate other intent into short English terms.
- `{"action":"list","name":"*","offset":6}` requests the second page. The first page starts at zero. Follow the returned offset. Each page has at most six names and short descriptions.
- `{"name":"android-compose-developer"}` loads only this skill and its local directory into the active turn. Search and list leave the active skill unchanged.
- `{"action":"end","name":"android-compose-developer"}` ends the active workflow. Past skill tool results are abbreviated when building the next turn’s history. The stored transcript stays intact.

The original inline layout remains for registries with at most 20 entries and no pack. For a pack upgrade, review the new revision, update the installer pin and expected count, regenerate the embedded index with `--generate-index`, check the group names in core, and run the integration test before replacing the installed version.
