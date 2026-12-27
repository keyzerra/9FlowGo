import PropTypes from "prop-types";
import { AUTHOR_CONFIG } from "@/shared/constants/config";

/** The author's line, on the login page and at the end of Settings. */
export default function MadeBy({ className = "" }) {
  return (
    <p className={`kz-made-by ${className}`}>
      <span>Made with</span>
      <svg viewBox="0 0 24 24" role="img" aria-label="love">
        <path d="M12 21 10.6 19.7C5.4 15 2 12 2 8.2 2 5.1 4.4 2.8 7.4 2.8c1.8 0 3.5.8 4.6 2.1 1.1-1.3 2.8-2.1 4.6-2.1 3 0 5.4 2.3 5.4 5.4 0 3.8-3.4 6.8-8.6 11.5z" />
      </svg>
      <span>by</span>
      <a href={AUTHOR_CONFIG.url} target="_blank" rel="noopener" data-i18n-skip="true">{AUTHOR_CONFIG.name}</a>
    </p>
  );
}

MadeBy.propTypes = { className: PropTypes.string };
