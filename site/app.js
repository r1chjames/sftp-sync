'use strict';

const COPY_SUCCESS = 'Copied to clipboard.';
const COPY_FAILURE = 'Copy failed. Select the text and copy it manually.';
let copyStatusTimer;

function announceCopyResult(message) {
  const status = document.getElementById('copy-status');
  if (!status) return;

  status.textContent = message;
  clearTimeout(copyStatusTimer);
  copyStatusTimer = setTimeout(() => {
    status.textContent = '';
  }, 2500);
}

function selectTab(tabs, selectedTab) {
  tabs.forEach((tab) => {
    const selected = tab === selectedTab;
    tab.setAttribute('aria-selected', String(selected));
    tab.setAttribute('tabindex', selected ? '0' : '-1');

    const panel = document.getElementById(tab.getAttribute('aria-controls'));
    if (panel) panel.hidden = !selected;
  });
}

function setupTabs() {
  document.querySelectorAll('[role="tablist"]').forEach((tablist) => {
    const tabs = Array.from(tablist.querySelectorAll('[role="tab"]'));
    if (!tabs.length) return;

    tabs.forEach((tab) => {
      tab.addEventListener('click', () => selectTab(tabs, tab));
    });

    tablist.addEventListener('keydown', (event) => {
      const eventTab = event.target.closest ? event.target.closest('[role="tab"]') : null;
      const currentTab = eventTab && tabs.includes(eventTab) ? eventTab : document.activeElement;
      const currentIndex = tabs.indexOf(currentTab);
      if (currentIndex === -1) return;

      let nextIndex;
      switch (event.key) {
        case 'ArrowLeft':
          nextIndex = (currentIndex - 1 + tabs.length) % tabs.length;
          break;
        case 'ArrowRight':
          nextIndex = (currentIndex + 1) % tabs.length;
          break;
        case 'Home':
          nextIndex = 0;
          break;
        case 'End':
          nextIndex = tabs.length - 1;
          break;
        default:
          return;
      }

      event.preventDefault();
      const nextTab = tabs[nextIndex];
      selectTab(tabs, nextTab);
      nextTab.focus();
    });
  });
}

function fallbackCopy(text, button) {
  const textarea = document.createElement('textarea');
  textarea.value = text;
  textarea.style.position = 'fixed';
  textarea.style.opacity = '0';
  document.body.appendChild(textarea);

  let copied = false;
  try {
    textarea.select();
    copied = document.execCommand('copy');
  } catch (error) {
    copied = false;
  } finally {
    textarea.remove();
    button.focus();
  }

  announceCopyResult(copied ? COPY_SUCCESS : COPY_FAILURE);
}

async function copyText(text, button) {
  if (
    typeof navigator !== 'undefined' &&
    navigator.clipboard &&
    typeof navigator.clipboard.writeText === 'function'
  ) {
    try {
      await navigator.clipboard.writeText(text);
      button.focus();
      announceCopyResult(COPY_SUCCESS);
      return;
    } catch (error) {
      // Use the selection-based fallback when the Clipboard API rejects.
    }
  }

  fallbackCopy(text, button);
}

function setupCopyButtons() {
  document.querySelectorAll('.copy-button').forEach((button) => {
    button.hidden = false;
    button.addEventListener('click', () => {
      const target = document.getElementById(button.getAttribute('data-copy'));
      if (!target) {
        announceCopyResult(COPY_FAILURE);
        return;
      }
      copyText(target.textContent || '', button);
    });
  });
}

function init() {
  setupTabs();
  setupCopyButtons();
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', init);
} else {
  init();
}
