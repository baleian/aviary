import { useState } from "react";
import { Link, NavLink, useMatch } from "react-router";
import { useProjects } from "../api/queries.ts";
import type { Me } from "../api/types.ts";
import { label } from "../lib/format.ts";
import { NewProject } from "../screens/NewProject.tsx";
import { signOut } from "../session/auth.ts";
import { setTheme, type Theme, useTheme } from "../theme.ts";
import { AdminBadge, AdminTile, Avatar, ProjectTile } from "../ui/Avatar.tsx";
import { Icon, Use } from "../ui/Icon.tsx";
import type { IconName } from "../ui/icons.ts";
import { Menu, MenuItem } from "../ui/Menu.tsx";
import { Segmented } from "../ui/Segmented.tsx";
import { self } from "../ui/who.ts";

const THEMES: [Theme, string, IconName][] = [
  ["system", "Auto", "monitor"],
  ["light", "Light", "sun"],
  ["dark", "Dark", "moon"],
];

function ThemeRow() {
  const { theme } = useTheme();
  return (
    <div className="row">
      Theme
      <Segmented choices={THEMES} value={theme} onChange={setTheme} />
    </div>
  );
}

// Account is the caller's button and its menu.
function Account({ me }: { me: Me }) {
  // Without an identity provider nobody signs in, and the caller has no ID.
  if (!me.id) {
    return (
      <Menu
        align="right"
        className="acct"
        button={(props) => (
          <button className="me open" type="button" {...props}>
            <Icon name="user" />
            No sign-in
            <Icon name="down" />
          </button>
        )}
      >
        <div className="who">
          <div>
            <b>No sign-in</b>
            <small>Everyone is an administrator here.</small>
          </div>
        </div>
        <hr />
        <ThemeRow />
      </Menu>
    );
  }
  const who = self(me);
  return (
    <Menu
      align="right"
      className="acct"
      button={(props) => (
        <button className="me" type="button" {...props}>
          <Avatar who={who} size="sm" />
          <span className="nm">{who.name}</span>
          {me.admin && <AdminBadge />}
          <Icon name="down" />
        </button>
      )}
    >
      <div className="who">
        <Avatar who={who} size="lg" />
        <div>
          <b>{who.name}</b>
          <small>{me.username || me.subject}</small>
        </div>
      </div>
      <hr />
      <MenuItem glyph="user" text="Your account" to="/me" />
      <ThemeRow />
      <hr />
      <MenuItem glyph="logout" text="Sign out" onClick={signOut} />
    </Menu>
  );
}

// Bar is the top bar of every signed-in screen: the switcher between the
// projects and the administration, the tabs of the one in view, and the
// caller's menu.
export function Bar({ me }: { me: Me }) {
  const { dark } = useTheme();
  const projects = useProjects().data ?? [];
  const slug = useMatch("/p/:project/*")?.params.project;
  const project = projects.find((other) => other.slug === slug);
  const admin = !!useMatch("/admin/*") && me.admin;
  const [creating, setCreating] = useState(false);
  return (
    <header className="nav">
      <Link
        className="logo"
        to={project ? `/p/${project.slug}` : "/projects"}
        aria-label="Aviary"
      >
        <Use symbol="wordmark" />
      </Link>
      <span className="slash" />
      <Menu
        className="sw"
        button={(props) => (
          <button
            className={project || admin ? "sw-b" : "sw-b none"}
            type="button"
            {...props}
          >
            {project ? (
              <>
                <ProjectTile project={project} />
                <span>{label(project)}</span>
              </>
            ) : admin ? (
              <>
                <AdminTile />
                <span>Administration</span>
              </>
            ) : (
              <span>Choose a project</span>
            )}
            <Icon name="updown" />
          </button>
        )}
      >
        <small className="h">Projects</small>
        <div className="list">
          {projects.map((other) => (
            <MenuItem
              key={other.id}
              lead={<ProjectTile project={other} />}
              text={label(other)}
              on={other.id === project?.id}
              to={`/p/${other.slug}`}
            />
          ))}
        </div>
        {!projects.length && (
          <div className="row">You are in no project yet.</div>
        )}
        <hr />
        <MenuItem glyph="grid" text="All projects" to="/projects" />
        {me.admin && (
          <>
            <MenuItem
              className="new"
              lead={
                <span className="box">
                  <Icon name="plus" />
                </span>
              }
              text="New project"
              onClick={() => setCreating(true)}
            />
            <hr />
            <MenuItem
              lead={<AdminTile />}
              text="Administration"
              on={admin}
              to="/admin"
            />
          </>
        )}
      </Menu>
      {project && (
        <nav className="navt" aria-label="Project">
          <NavLink
            to={`/p/${project.slug}`}
            end
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            Overview
          </NavLink>
          <NavLink
            to={`/p/${project.slug}/agents`}
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            Agents
          </NavLink>
          <span className="navt-sep" />
          <NavLink
            to={`/p/${project.slug}/providers`}
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            <span className="long">Model providers</span>
            <span className="short">Models</span>
          </NavLink>
          <NavLink
            to={`/p/${project.slug}/mcp-servers`}
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            <span className="long">MCP servers</span>
            <span className="short">MCP</span>
          </NavLink>
          <NavLink
            to={`/p/${project.slug}/secret-stores`}
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            <span className="long">Secret stores</span>
            <span className="short">Secrets</span>
          </NavLink>
          <span className="navt-sep" />
          <NavLink
            to={`/p/${project.slug}/members`}
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            Members
          </NavLink>
        </nav>
      )}
      {admin && (
        <nav className="navt" aria-label="Administration">
          <NavLink
            to="/admin/roles"
            className={({ isActive }) => (isActive ? "on" : undefined)}
          >
            Roles
          </NavLink>
        </nav>
      )}
      <div className="nav-r">
        <button
          className="ib"
          type="button"
          title={
            dark ? "Switch to the light theme" : "Switch to the dark theme"
          }
          onClick={() => setTheme(dark ? "light" : "dark")}
        >
          <Icon name={dark ? "sun" : "moon"} className="lg" />
        </button>
        <Account me={me} />
      </div>
      {creating && <NewProject onClose={() => setCreating(false)} />}
    </header>
  );
}
