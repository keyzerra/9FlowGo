import PropTypes from "prop-types";

const FIRST = 0x1f1e6; // the regional indicator letter A

// Windows has no flag emoji and shows two letters instead, so flags are
// pictures: public/flags, drawn from Noto Color Emoji. Other emoji stay text.
export default function Flag({ emoji }) {
  const code = Array.from(emoji, (c) => c.codePointAt(0) - FIRST);
  if (code.length !== 2 || code.some((n) => n < 0 || n > 25)) return emoji;
  const file = String.fromCharCode(...code.map((n) => n + 97));
  // eslint-disable-next-line @next/next/no-img-element
  return <img src={`/flags/${file}.png`} alt="" className="kz-flag" />;
}

Flag.propTypes = { emoji: PropTypes.string.isRequired };
