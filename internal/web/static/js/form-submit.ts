/**
 * Registers the form's submit handler and only then enables the form.
 *
 * The templates render the submit button disabled, so the browser's native
 * submit (a GET to the current URL with every field in the query string) cannot
 * run before this handler exists. The inputs are enabled too: a submit in flight
 * disables them, and Firefox restores that state when the page is reloaded.
 */
export const bindSubmit = (
  form: HTMLFormElement,
  submitButton: HTMLButtonElement,
  handleSubmit: (e: SubmitEvent) => Promise<void>
): void => {
  form.addEventListener("submit", (e) => {
    void handleSubmit(e);
  });
  for (const input of form.querySelectorAll<HTMLInputElement>("input")) {
    input.disabled = false;
  }
  submitButton.disabled = false;
};

/**
 * Runs a page's init function and, if it throws, tells the user in the form's
 * submit error area. The submit button stays disabled in that case, and
 * without a message the form would just look broken.
 */
export const runInit = (start: () => void): void => {
  try {
    start();
  } catch (err) {
    const errors = document.querySelector<HTMLElement>("#form div[data-purpose='submit'] > div[data-purpose='errors']");
    if (errors) {
      errors.textContent =
        "This form could not start. Reload the page; if that does not help, contact your administrator.";
    }
    throw err;
  }
};
