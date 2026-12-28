/**
 * Guest Lock Manager - Main Application Entry Point
 * 
 * Bootstraps the application, initializes services, and sets up navigation.
 */

import 'bootstrap/dist/js/bootstrap.bundle.min.js';
import './styles/main.scss';

import { api } from './services/api';
import { websocket } from './services/websocket';
import { Dashboard } from './components/dashboard';
import { CalendarList } from './components/calendar-list';
import { LockList } from './components/lock-list';
import { StaticPinList } from './components/static-pin-list';
import { GuestList } from './components/guest-list';
import { Settings } from './components/settings';
import { SlotMapPage } from './components/slot-map';
import { Notifications, type NotificationPayload } from './components/notifications';
import { initializePageHandlers, initializePageListeners } from './services/page-handlers';

// Page components registry
const pages: Record<string, () => Promise<string>> = {
  dashboard: Dashboard,
  calendars: CalendarList,
  guests: GuestList,
  locks: LockList,
  'static-pins': StaticPinList,
  'slot-map': SlotMapPage,
  settings: Settings,
};

// Initialize notifications
const notifications = new Notifications();

/**
 * Navigate to a page by name.
 */
let navSeq = 0;

async function navigateTo(pageName: string): Promise<void> {
  const pageContent = document.getElementById('page-content');
  if (!pageContent) return;
  // A later navigation replaces this one: its result must not overwrite the
  // newer page (or leave the tabs pointing at another page).
  const seq = ++navSeq;

  // Show loading state
  pageContent.innerHTML = `
    <div class="text-center py-5">
      <div class="spinner-border text-primary" role="status">
        <span class="visually-hidden">Loading…</span>
      </div>
    </div>
  `;

  // Update navigation active state
  // Sub-pages highlight their parent tab.
  const navPage = ({ 'slot-map': 'locks' } as Record<string, string>)[pageName] ?? pageName;
  document.querySelectorAll('.nav-link').forEach(link => {
    link.classList.toggle('active', link.getAttribute('data-page') === navPage);
  });

  // Load page content
  const pageLoader = pages[pageName];
  if (pageLoader) {
    try {
      const html = await pageLoader();
      if (seq !== navSeq) return;
      pageContent.innerHTML = html;
      setupPageListeners(pageName);
    } catch (error) {
      console.error(`Error loading page ${pageName}:`, error);
      if (seq !== navSeq) return;
      pageContent.innerHTML = `
        <div class="alert alert-danger">
          <h4>Couldn't load this page</h4>
          <p>Reload the page to try again. If it keeps failing, check the add-on's log.</p>
        </div>
      `;
    }
  } else {
    pageContent.innerHTML = `
      <div class="alert alert-warning">
        <h4>Page not found</h4>
        <p>The page "${pageName}" does not exist.</p>
      </div>
    `;
  }
}

/**
 * Initialize event handlers for the current page.
 */
function setupPageListeners(pageName: string): void {
  // Initialize page-specific event listeners
  initializePageListeners(pageName);
  console.log(`Initialized handlers for page: ${pageName}`);
}

/**
 * Update connection status indicator.
 */
function updateConnectionStatus(connected: boolean): void {
  const statusEl = document.getElementById('connection-status');
  if (!statusEl) return;

  if (connected) {
    statusEl.className = 'badge bg-success';
    statusEl.innerHTML = '<span class="status-dot connected"></span> Connected';
  } else {
    statusEl.className = 'badge bg-danger';
    statusEl.innerHTML = '<span class="status-dot disconnected"></span> Disconnected';
  }
}

/**
 * Initialize the application.
 */
async function init(): Promise<void> {
  console.log('Guest Lock Manager starting...');

  // Initialize global page handlers for inline onclick events
  initializePageHandlers();

  // Set up navigation handlers
  // Delegated, so links and buttons inside page content (e.g. the Locks
  // page's "Lock PIN management" button) navigate too.
  document.addEventListener('click', (e) => {
    const link = (e.target as HTMLElement).closest<HTMLElement>('[data-page]');
    const pageName = link?.getAttribute('data-page');
    if (!link || !pageName) return;
    e.preventDefault();
    navigateTo(pageName);
    history.pushState({ page: pageName }, '', `#${pageName}`);
  });

  // Handle browser back/forward
  window.addEventListener('popstate', (e) => {
    const pageName = e.state?.page || window.location.hash.slice(1) || 'dashboard';
    navigateTo(pageName);
  });

  // Initialize WebSocket connection
  websocket.onConnect(() => updateConnectionStatus(true));
  websocket.onDisconnect(() => updateConnectionStatus(false));
  websocket.onMessage((msg) => {
    console.log('WebSocket message:', msg);
    // Handle real-time updates
    if (msg.type === 'notification') {
      notifications.show(msg.payload as NotificationPayload);
    }
  });
  websocket.connect();

  // Check API health
  try {
    const health = await api.getHealth();
    console.log('API health:', health);
  } catch (error) {
    console.error('API health check failed:', error);
    notifications.show({
      level: 'error',
      title: 'Can\'t reach the add-on',
      message: 'The add-on\'s server didn\'t answer. Check that the add-on is running, then reload the page.',
      dismissible: true,
    });
  }

  // Load initial page
  const initialPage = window.location.hash.slice(1) || 'dashboard';
  navigateTo(initialPage);

  console.log('Guest Lock Manager initialized');
}

// Start the application
document.addEventListener('DOMContentLoaded', init);

