# Brokkr

The workshop of Odin: skills, plugins and tools for agents, each with its versions.

**Coming soon.** There is no program to run yet. The first part is here: [`bundle`](bundle), the package that names a set of files by one digest and checks them. The rest of this page says what Brokkr is going to do. It can still change while it is designed.

## What it will do

- Keep skills: instructions, files and scripts that an agent loads when it needs them.
- Keep plugins: skills, hooks and tool servers in one bundle.
- Let an organization define tools of its own, and choose which are used.

What an agent may do with a tool is for [Forseti](https://github.com/iRavenIO/forseti) to say.

## What a checker is shown

Brokkr does not trust what an author says about a skill. It computes facts from the files: which programs run when the skill loads, which tools it uses without a question, which servers it asks for, which scripts and addresses it holds, and which characters nobody can see. What Brokkr does not know, such as an unknown field in the head of `SKILL.md`, it refuses. It also refuses a file that agents obey as standing instructions, such as `CLAUDE.md` or `AGENTS.md`: a template needs another name, for example `CLAUDE.md.template`.

The fact `hosts` lists the addresses that a text names. It cannot say what an agent will fetch because a text told it to. That is stopped by the network rule of the place where the agent runs.

## Part of Odin

Odin is a back end for AI agents that you run yourself: sign-in, a gateway to models, traces, and encrypted data for each person. Those parts work today. See [odin.iraven.io](https://odin.iraven.io). The charts are in [`asgard`](https://github.com/iRavenIO/asgard).

The parts of Odin have names from the old stories of the North. Brokkr is one of the two brothers who made the hammer of Thor.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
