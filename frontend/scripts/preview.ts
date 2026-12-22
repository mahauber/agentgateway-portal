import { preview } from "vite";

export const base = "http://127.0.0.1:4173";

export async function withPreview<T>(run: () => Promise<T>): Promise<T> {
  const server = await preview();
  try {
    return await run();
  } finally {
    await server.close();
  }
}
