import { spawn } from "node:child_process";

export const base = "http://127.0.0.1:4173";

async function waitForServer() {
  for (let i = 0; i < 100; i++) {
    if (
      await fetch(base).then(
        (r) => r.ok,
        () => false,
      )
    )
      return;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`nothing answers at ${base}`);
}

export async function withPreview<T>(run: () => Promise<T>): Promise<T> {
  const server = spawn("npx", ["vite", "preview"], { stdio: "ignore", detached: true });
  try {
    await waitForServer();
    return await run();
  } finally {
    if (server.pid) process.kill(-server.pid);
  }
}
