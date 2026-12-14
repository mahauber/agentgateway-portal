import { mount } from "svelte";
import "./app.css";
import App from "./App.svelte";
import { createTheme } from "./lib/theme";

const theme = createTheme(document.documentElement, window.matchMedia("(prefers-color-scheme: dark)"), {
  getItem: (key) => localStorage.getItem(key),
  setItem: (key, value) => localStorage.setItem(key, value),
});

const target = document.getElementById("app");
if (target) mount(App, { target, props: { theme } });
