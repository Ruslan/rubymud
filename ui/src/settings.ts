import { mount } from 'svelte';
import SettingsApp from './SettingsApp.svelte';
import { installDesktopLinkRouting } from './desktopOpen';

installDesktopLinkRouting(document);

const app = mount(SettingsApp, {
  target: document.getElementById('app')!,
});

export default app;
