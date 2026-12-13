import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import { zhCN } from './locales/zh-CN';
import { enUS } from './locales/en-US';

export type SupportedLanguage = 'zh-CN' | 'en-US';

export function getInitialLanguage(): SupportedLanguage {
  try {
    const saved = localStorage.getItem('owl:lang');
    if (saved === 'en-US' || saved === 'zh-CN') return saved;
  } catch {
    // ignore storage errors
  }
  return 'zh-CN';
}

void i18n.use(initReactI18next).init({
  resources: {
    'zh-CN': { translation: zhCN },
    'en-US': { translation: enUS },
  },
  lng: getInitialLanguage(),
  fallbackLng: 'zh-CN',
  interpolation: {
    escapeValue: false,
  },
});

export function setAppLanguage(lang: SupportedLanguage): void {
  const normalized: SupportedLanguage = lang === 'en-US' ? 'en-US' : 'zh-CN';
  void i18n.changeLanguage(normalized);
  try {
    localStorage.setItem('owl:lang', normalized);
  } catch {
    // ignore
  }
  if (typeof document !== 'undefined') {
    document.documentElement.lang = normalized;
  }
}

export default i18n;
