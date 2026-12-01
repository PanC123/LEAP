/**
 * 全局确认对话框。
 *
 * 原生 window.confirm 的字体、间距和暗色主题由浏览器决定，无法与页面统一；
 * 这里使用一个轻量的 DOM 对话框替代，保持与页面一致的字体和按钮样式。
 */

export interface ConfirmOptions {
  title?: string;
  message: string;
  confirmText?: string;
  cancelText?: string;
  tone?: 'default' | 'danger';
}

let activeClose: ((value: boolean) => void) | null = null;

/** confirmDialog 打开确认框，返回用户是否确认。 */
export function confirmDialog(options: ConfirmOptions | string): Promise<boolean> {
  const opts: ConfirmOptions = typeof options === 'string' ? { message: options } : options;

  // 同一时间只保留一个确认框；旧对话框按取消处理。
  activeClose?.(false);

  return new Promise<boolean>((resolve) => {
    const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const backdrop = document.createElement('div');
    backdrop.className = 'confirm-backdrop';

    const dialog = document.createElement('div');
    dialog.className = 'confirm';
    dialog.setAttribute('role', 'dialog');
    dialog.setAttribute('aria-modal', 'true');
    dialog.setAttribute('aria-labelledby', 'confirm-title');
    dialog.setAttribute('aria-describedby', 'confirm-message');

    const title = document.createElement('h2');
    title.className = 'confirm__title';
    title.id = 'confirm-title';
    title.textContent = opts.title ?? '请确认';

    const message = document.createElement('p');
    message.className = 'confirm__message';
    message.id = 'confirm-message';
    message.textContent = opts.message;

    const actions = document.createElement('div');
    actions.className = 'confirm__actions';

    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'btn btn--secondary';
    cancel.textContent = opts.cancelText ?? '取消';

    const confirm = document.createElement('button');
    confirm.type = 'button';
    confirm.className = `btn${opts.tone === 'danger' ? ' btn--danger' : ''}`;
    confirm.textContent = opts.confirmText ?? '确认';

    actions.append(cancel, confirm);
    dialog.append(title, message, actions);
    backdrop.appendChild(dialog);

    let settled = false;
    const close = (value: boolean) => {
      if (settled) return;
      settled = true;
      document.removeEventListener('keydown', onKeyDown);
      document.body.classList.remove('has-confirm');
      if (activeClose === close) activeClose = null;
      backdrop.classList.remove('confirm-backdrop--open');
      window.setTimeout(() => {
        backdrop.remove();
        previousFocus?.focus();
        resolve(value);
      }, 120);
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        close(false);
      } else if (event.key === 'Tab') {
        // 简单焦点环：仅两个按钮，避免 Tab 跳出对话框。
        event.preventDefault();
        const target = document.activeElement === cancel ? confirm : cancel;
        target.focus();
      }
    };

    cancel.addEventListener('click', () => close(false));
    confirm.addEventListener('click', () => close(true));
    backdrop.addEventListener('click', (event) => {
      if (event.target === backdrop) close(false);
    });
    document.addEventListener('keydown', onKeyDown);
    document.body.classList.add('has-confirm');
    document.body.appendChild(backdrop);
    activeClose = close;

    // 下一帧再加 open 类，让过渡生效。
    window.requestAnimationFrame(() => {
      backdrop.classList.add('confirm-backdrop--open');
      confirm.focus();
    });
  });
}
