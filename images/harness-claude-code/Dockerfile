FROM aviary-harness-base:dev
USER root
ARG NPM_CONFIG_REGISTRY
RUN --mount=type=cache,target=/root/.npm \
    npm install --global @agentclientprotocol/claude-agent-acp@0.109.1
# Every session starts in bypassPermissions mode, in which Claude Code acts
# without asking, except for what only a person can answer, such as approving
# a plan. WebFetch does not check a host with api.anthropic.com first: the
# installation decides which hosts a session reaches.
COPY managed-settings.json /etc/claude-code/managed-settings.json
COPY --chmod=755 claude-agent-acp-aviary /usr/local/bin/claude-agent-acp-aviary
# No telemetry, error reports, update checks or feature flags. Claude Code
# reads instructions for every session from CLAUDE.md in its directory in the
# session home, and skills from that directory too. Its ACP adapter titles an
# MCP tool call "server: tool".
ENV CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 \
    AVIARY_ACP_SUBAGENTS=1 \
    AVIARY_HARNESS_COMMAND=claude-agent-acp-aviary \
    AVIARY_INSTRUCTIONS_FILE=/home/.claude/CLAUDE.md \
    AVIARY_SKILLS_DIR=/home/.claude/skills \
    AVIARY_MCP_TOOL_TITLE="{server}: {tool}"
USER 10000:10000
