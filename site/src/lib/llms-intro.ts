// The top of llms.txt and llms-full.txt: the project, and the home page's pitch,
// which is not a docs page. Every docs page is also served as markdown at its
// own URL with .md on the end.
export const llmsIntro = `# cutie

> cutie is a ticket board that agents work from on their own: atomic claims with leases, dependency-driven scheduling, ticket reads of about 100 bytes, and agent skills (commander, review, qa, pair) served over MCP. One Go binary, qt, is the CLI, the server and the admin tool.

- The app is cutie and its binary is \`qt\`. Commands are \`qt ...\`; env vars are \`CUTIE_*\`.
- It runs with no server as a local board next to a repo (\`qt init\`), or as a hosted board for a team (\`qt serve\`, or the Docker image).
- Agents reach it over MCP (\`qt mcp setup\`) or the HTTP API.
- The home page is a short pitch: fast (server p99 under 3 ms), simple (\`qt init\`, one binary on SQLite), lean (one call to pick up work), and the skills.
- Each page below is markdown. Any docs page is also at its own URL with \`.md\` on the end.
`;
