import { mount } from "svelte";
import "./app.css";
import App from "./App.svelte";
import { followSystemTheme } from "./lib/theme";

followSystemTheme(document.documentElement, window.matchMedia("(prefers-color-scheme: dark)"));

const target = document.getElementById("app");
if (target) mount(App, { target });
