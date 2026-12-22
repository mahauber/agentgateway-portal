import { errorMessage } from "./api";

export class Resource<T> {
  data = $state.raw<T | null>(null);
  error = $state("");
  status = $state(0);
  code = $state("");
  loading = $state(true);
  private seq = 0;

  async load(fetcher: () => Promise<T>) {
    const seq = ++this.seq;
    this.loading = true;
    this.error = "";
    this.status = 0;
    this.code = "";
    try {
      const data = await fetcher();
      if (seq === this.seq) this.data = data;
    } catch (error) {
      if (seq === this.seq) {
        this.error = errorMessage(error);
        this.status = (error as { status?: number }).status ?? 0;
        this.code = (error as { code?: string }).code ?? "";
      }
    } finally {
      if (seq === this.seq) this.loading = false;
    }
  }
}
