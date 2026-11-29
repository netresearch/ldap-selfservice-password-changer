/**
 * Registers the form's submit handler and only then enables its submit button.
 *
 * The templates render the submit button disabled, so the browser's native
 * submit (a GET to the current URL with every field in the query string) cannot
 * run before this handler exists.
 */
export const bindSubmit = (
  form: HTMLFormElement,
  submitButton: HTMLButtonElement,
  handleSubmit: (e: SubmitEvent) => Promise<void>
): void => {
  form.addEventListener("submit", (e) => {
    void handleSubmit(e);
  });
  submitButton.disabled = false;
};
