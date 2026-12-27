import PropTypes from "prop-types";
import ProviderIcon from "@/shared/components/ProviderIcon";
import { modelName } from "../arena/modelName";

/** Shows the chosen model and opens the model picker. */
export default function ModelButton({ model, onClick, disabled }) {
  const m = model ? modelName(model) : null;
  return (
    <button type="button" className="kz-inj-model lg-inset" onClick={onClick} disabled={disabled} aria-haspopup="dialog" title={model || undefined}>
      {m && <ProviderIcon src={`/providers/${m.icon}.png`} alt="" size={22} className="size-[22px] shrink-0 rounded-md object-contain" fallbackText={m.provider.slice(0, 2).toUpperCase()} />}
      {m ? <span><b data-i18n-skip="true">{m.name}</b> <small>{m.provider}</small></span> : <span>Choose a model</span>}
      <span className="material-symbols-outlined" aria-hidden="true">expand_more</span>
    </button>
  );
}

ModelButton.propTypes = { model: PropTypes.string, onClick: PropTypes.func.isRequired, disabled: PropTypes.bool };
