// Shared theme and density toggle functionality

/**
 * Dispatched on `document` whenever a theme has been applied. Shared so that a
 * rename cannot silently detach a listener — TypeScript resolves the import,
 * a string literal in two files would not.
 */
export const THEME_CHANGE_EVENT = "themechange";

export type ThemeMode = "light" | "dark" | "auto";
export type DensityMode = "auto" | "comfortable" | "compact";
export type DensityState = "comfortable" | "compact"; // actual applied state

/**
 * Reads a stored preference. A browser that blocks site data throws on any
 * localStorage access; the preference then falls back to the default, so the
 * page's form still starts.
 */
const readSetting = (key: string): string | null => {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
};

/** Stores a preference; a blocked localStorage only means it is not kept. */
const writeSetting = (key: string, value: string): void => {
  try {
    localStorage.setItem(key, value);
  } catch {
    // Site data is blocked; the preference applies to this page only.
  }
};

/**
 * Initialize theme toggle functionality
 * Handles three-state theme cycling: auto → light → dark → auto
 */
export const initThemeToggle = () => {
  const themeToggle = document.getElementById("themeToggle");
  const themeLightIcon = document.getElementById("theme-light");
  const themeDarkIcon = document.getElementById("theme-dark");
  const themeAutoIcon = document.getElementById("theme-auto");

  if (themeToggle && themeLightIcon && themeDarkIcon && themeAutoIcon) {
    // Initialize button state from localStorage
    const storedTheme = (readSetting("theme") ?? "auto") as ThemeMode;

    const applyTheme = (theme: ThemeMode) => {
      themeToggle.dataset["theme"] = theme;

      // Update icon visibility
      themeLightIcon.classList.toggle("hidden", theme !== "light");
      themeDarkIcon.classList.toggle("hidden", theme !== "dark");
      themeAutoIcon.classList.toggle("hidden", theme !== "auto");

      // Update ARIA label to communicate current state and next action
      const nextTheme: ThemeMode = theme === "auto" ? "light" : theme === "light" ? "dark" : "auto";
      const themeLabels = {
        light: "Light mode",
        dark: "Dark mode",
        auto: "Auto mode (follows system preference)"
      };
      const themeMessage = `Theme: ${themeLabels[theme]}. Click to switch to ${themeLabels[nextTheme]}`;
      themeToggle.setAttribute("aria-label", themeMessage);
      themeToggle.title = themeMessage; // sighted-user tooltip on hover

      // Apply theme
      if (theme === "light") {
        document.documentElement.classList.remove("dark");
        writeSetting("theme", "light");
      } else if (theme === "dark") {
        document.documentElement.classList.add("dark");
        writeSetting("theme", "dark");
      } else {
        // Auto: follow OS preference
        const prefersDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
        document.documentElement.classList.toggle("dark", prefersDark);
        writeSetting("theme", "auto");
      }

      // Anything that has to follow the applied theme but cannot read a CSS
      // class — the Cloudflare Turnstile widget, whose theme is fixed at
      // render time — listens for this. Listeners read the applied theme from
      // the `dark` class; the event carries no detail, because the mode this
      // function receives ("auto") is not the theme that ends up applied.
      document.dispatchEvent(new CustomEvent(THEME_CHANGE_EVENT));
    };

    // Initialize on load
    applyTheme(storedTheme);

    // In "auto" the applied theme is the operating system's, so it has to be
    // re-applied when that changes — otherwise "auto" only follows the system
    // as of page load. initDensityToggle monitors its own queries the same way.
    const colorSchemeQuery = window.matchMedia("(prefers-color-scheme: dark)");
    colorSchemeQuery.addEventListener("change", () => {
      if ((themeToggle.dataset["theme"] ?? "auto") === "auto") {
        applyTheme("auto");
      }
    });

    // Cycle through states: auto -> light -> dark -> auto
    themeToggle.addEventListener("click", () => {
      const currentTheme = (themeToggle.dataset["theme"] ?? "auto") as ThemeMode;
      const nextTheme: ThemeMode = currentTheme === "auto" ? "light" : currentTheme === "light" ? "dark" : "auto";
      applyTheme(nextTheme);
    });
  }
};

/**
 * Initialize density toggle functionality
 * Handles three-state density cycling: auto → comfortable → compact → auto
 */
export const initDensityToggle = () => {
  const densityToggle = document.getElementById("densityToggle");
  const densityComfortableIcon = document.getElementById("density-comfortable");
  const densityCompactIcon = document.getElementById("density-compact");
  const densityAutoIcon = document.getElementById("density-auto");

  if (densityToggle && densityComfortableIcon && densityCompactIcon && densityAutoIcon) {
    // Determine appropriate density based on system preferences
    const determineDensityFromPreferences = (): DensityState => {
      const isTouch = window.matchMedia("(pointer: coarse)").matches;
      const highContrast = window.matchMedia("(prefers-contrast: more)").matches;

      // Touch devices or high contrast mode → comfortable (more space, better accessibility)
      if (isTouch || highContrast) return "comfortable";

      // Desktop with mouse and normal contrast → compact (space-efficient)
      return "compact";
    };

    // Apply density mode and update UI
    const applyDensity = (mode: DensityMode) => {
      // Store user's mode preference (not the applied state)
      densityToggle.dataset["densityMode"] = mode;
      writeSetting("densityMode", mode);

      // Determine actual state to apply
      const actualState: DensityState = mode === "auto" ? determineDensityFromPreferences() : mode;

      // Single source of truth: <html data-density="..."> — the `comfortable`
      // / `compact` variants in tailwind.css key off this attribute and cascade
      // to every descendant.
      document.documentElement.dataset["density"] = actualState;
      document.documentElement.classList.toggle("compact", actualState === "compact");

      // Update icon visibility (show only current mode's icon)
      densityComfortableIcon.classList.toggle("hidden", mode !== "comfortable");
      densityCompactIcon.classList.toggle("hidden", mode !== "compact");
      densityAutoIcon.classList.toggle("hidden", mode !== "auto");

      // Update ARIA label for accessibility
      const modeLabels = {
        auto: "Auto density (follows system preferences)",
        comfortable: "Comfortable mode (WCAG AAA, spacious layout with all labels)",
        compact: "Compact mode (WCAG AA, simplified layout with hidden labels)"
      };

      const nextMode: DensityMode = mode === "auto" ? "comfortable" : mode === "comfortable" ? "compact" : "auto";

      const densityMessage = `Density: ${modeLabels[mode]}. Click to switch to ${modeLabels[nextMode]}`;
      densityToggle.setAttribute("aria-label", densityMessage);
      densityToggle.title = densityMessage; // sighted-user tooltip on hover
    };

    // Initialize on page load
    const storedMode = (readSetting("densityMode") ?? "auto") as DensityMode;
    applyDensity(storedMode);

    // Set up reactive monitoring for system preference changes
    const setupPreferenceMonitoring = () => {
      const touchQuery = window.matchMedia("(pointer: coarse)");
      const contrastQuery = window.matchMedia("(prefers-contrast: more)");

      const updateIfAuto = () => {
        const currentMode = densityToggle.dataset["densityMode"] as DensityMode;
        // Only re-evaluate if in auto mode
        if (currentMode === "auto") {
          applyDensity("auto"); // Re-run preference detection
        }
      };

      // Listen for system preference changes (supported in modern browsers)
      touchQuery.addEventListener("change", updateIfAuto);
      contrastQuery.addEventListener("change", updateIfAuto);
    };

    setupPreferenceMonitoring();

    // Button click handler - cycle through states
    densityToggle.addEventListener("click", () => {
      const currentMode = (densityToggle.dataset["densityMode"] ?? "auto") as DensityMode;

      // Cycle: auto → comfortable → compact → auto
      const nextMode: DensityMode =
        currentMode === "auto" ? "comfortable" : currentMode === "comfortable" ? "compact" : "auto";

      applyDensity(nextMode);
    });
  }
};
