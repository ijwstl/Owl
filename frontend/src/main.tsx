import React from 'react';
import ReactDOM from 'react-dom/client';
import './i18n';
import { ensureWailsRuntime } from './api/client';
import App from './App';
import { TrayPopoverView } from './views/TrayPopoverView';
import './index.css';

// Load Wails v3 runtime in desktop WebView so native drag-and-drop & events activate immediately.
void ensureWailsRuntime();

const isTrayPopover =
  typeof window !== 'undefined' &&
  new URLSearchParams(window.location.search).get('view') === 'tray';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    {isTrayPopover ? <TrayPopoverView /> : <App />}
  </React.StrictMode>
);
