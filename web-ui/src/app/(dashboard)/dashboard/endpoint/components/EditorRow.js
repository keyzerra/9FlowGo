import PropTypes from "prop-types";
import styles from "./KeyEditor.module.css";

// One setting of a key: what it is on the left, its control on the right, and
// below that what the chosen value still needs.
export default function EditorRow({ icon, label, htmlFor, hint, control, children, ...props }) {
  const Label = htmlFor ? "label" : "span";
  return (
    <div className={styles.row} {...props}>
      <span className="kz-icon-tile" aria-hidden="true">
        <span className="material-symbols-outlined">{icon}</span>
      </span>
      <div className={styles.text}>
        <Label htmlFor={htmlFor}>{label}</Label>
        <p>{hint}</p>
      </div>
      <div className={styles.control}>{control}</div>
      {children && <div className={styles.more}>{children}</div>}
    </div>
  );
}

EditorRow.propTypes = {
  icon: PropTypes.string.isRequired,
  label: PropTypes.string.isRequired,
  htmlFor: PropTypes.string,
  hint: PropTypes.string.isRequired,
  control: PropTypes.node.isRequired,
  children: PropTypes.node,
};
