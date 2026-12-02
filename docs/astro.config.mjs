import { defineConfig } from "astro/config";
import { satteri } from "@astrojs/markdown-satteri";
import starlight from "@astrojs/starlight";
import starlightLinksValidator from "starlight-links-validator";

// Pages link to each other by file path, so the links also work when the
// files are read in the repository. route turns such a link into the page's
// address: its file's path under this directory, without the extension.
const pages = new URL("./src/content/docs/", import.meta.url).href;

function route(url, fileURL) {
  const [path, anchor] = url.split("#");
  if (!fileURL || !/\.mdx?$/.test(path) || /^[a-z][a-z0-9+.-]*:/i.test(path))
    return url;
  const file = new URL(path, fileURL).href;
  if (!file.startsWith(pages)) return url;
  const page = file
    .slice(pages.length)
    .replace(/(^|\/)index\.mdx?$|\.mdx?$/, "$1");
  const slash = page && !page.endsWith("/") ? "/" : "";
  return `/${page}${slash}${anchor ? `#${anchor}` : ""}`;
}

const fileLinks = ({ fileURL }) => {
  const visit = (node, ctx) =>
    ctx.setProperty(node, "url", route(node.url, fileURL));
  return { name: "file-links", link: visit, definition: visit };
};

export default defineConfig({
  markdown: { processor: satteri({ mdastPlugins: [fileLinks] }) },
  integrations: [
    starlight({
      title: "Aviary",
      description:
        "Aviary runs AI agent harnesses on Kubernetes as A2A agents, with a sandbox for every conversation.",
      logo: {
        light: "./src/assets/wordmark.svg",
        dark: "./src/assets/wordmark-dark.svg",
        replacesTitle: true,
      },
      favicon: "/favicon.svg",
      social: [
        {
          icon: "github",
          label: "GitHub",
          href: "https://github.com/baleian/aviary",
        },
      ],
      editLink: {
        baseUrl: "https://github.com/baleian/aviary/edit/main/docs/",
      },
      customCss: [
        "@fontsource-variable/plus-jakarta-sans",
        "@fontsource-variable/jetbrains-mono",
        "./src/styles/theme.css",
      ],
      components: { ThemeSelect: "./src/components/ThemeSelect.astro" },
      // Fails the build on a link to a missing page or heading. Links to
      // localhost are allowed, since pages name the local cluster's addresses.
      plugins: [starlightLinksValidator({ errorOnLocalLinks: false })],
      sidebar: [
        {
          label: "Start here",
          items: [
            "start/overview",
            "start/quick-start",
            "start/concepts",
            "start/how-it-works",
          ],
        },
        {
          label: "Use",
          items: [
            "use/web-ui",
            "use/projects",
            "use/model-providers",
            "use/mcp-servers",
            "use/secret-stores",
            "use/agents",
            "use/sessions",
            "use/surfaces",
            "use/approvals",
          ],
        },
        {
          label: "Operate",
          items: [
            "operate/installation",
            "operate/authentication",
            "operate/egress",
            "operate/storage",
            "operate/capacity",
            "operate/web-ui",
            "operate/observability",
            "operate/upgrades",
            "operate/harness-images",
            "operate/plugins",
            "operate/mirrors",
          ],
        },
        {
          label: "Contribute",
          items: [
            "contribute/overview",
            "contribute/development",
            "contribute/testing",
            "contribute/database-migrations",
            "contribute/documentation",
          ],
        },
        {
          label: "Reference",
          items: [
            {
              label: "API",
              items: [
                "reference/api/overview",
                "reference/api/projects",
                "reference/api/connections",
                "reference/api/agents",
                "reference/api/sessions",
                "reference/api/turns",
                "reference/api/events",
                "reference/api/a2a",
              ],
            },
            "reference/extensions/activity/v1",
            "reference/configuration",
            "reference/metrics",
          ],
        },
      ],
    }),
  ],
});
