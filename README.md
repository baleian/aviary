# Aviary

AI agent harnesses on Kubernetes, as A2A agents with a sandbox for every
conversation.

Aviary turns AI agent harnesses, such as OpenCode, Codex and Claude Code,
into agents that people and other software can call. You describe an agent
once: a harness, a model, and the instructions and tools that it works with.
Aviary serves it over the
[Agent2Agent (A2A) protocol](https://a2a-protocol.org), and runs each
conversation in a sandbox of its own on Kubernetes.
[Agent Substrate](https://github.com/agent-substrate/substrate) runs the
sandboxes: a sandbox sleeps while its conversation is idle, and wakes with
its files for the next message.

> **Status:** Aviary is at an early stage. The repository is being rebuilt
> around its core, and cannot be installed yet.

## License

[Apache License 2.0](LICENSE)
