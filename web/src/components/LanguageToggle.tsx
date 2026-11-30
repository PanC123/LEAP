/**
 * LanguageToggle 在中文 / English 之间切换。
 *
 * 文案本身不进入翻译字典，避免切换时按钮自己也被翻译成看不懂的文字。
 */
import { useLanguage } from '../i18n';

export function LanguageToggle({ className = '' }: { className?: string }): JSX.Element {
  const { lang, toggle } = useLanguage();
  return (
    <button
      type="button"
      className={`btn btn--secondary btn--sm ${className}`.trim()}
      onClick={toggle}
      title={lang === 'en' ? '切换到中文' : 'Switch to English'}
      data-i18n-skip
    >
      {lang === 'en' ? '中文' : 'EN'}
    </button>
  );
}
