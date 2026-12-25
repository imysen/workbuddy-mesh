import * as Select from '@radix-ui/react-select';
import {Check, ChevronDown, ChevronUp} from 'lucide-react';
import {Children, isValidElement, type ReactNode} from 'react';

// Keep the existing option labels (including dynamic counts) as the single source
// for the trigger, the typeahead text and the list. Radix reserves the empty value.
export function Choice({value, onValueChange, children, suffix, disabled, className = '', 'aria-label': label}: {
  value: string; onValueChange: (value: string) => void; children: ReactNode;
  suffix?:ReactNode; disabled?: boolean; className?: string; 'aria-label': string;
}) {
  const options = Children.toArray(children).flatMap(child =>
    isValidElement<{value:string; disabled?:boolean; children:ReactNode}>(child) ? [child.props] : []);
  return <Select.Root value={`:${value}`} onValueChange={v => onValueChange(v.slice(1))} disabled={disabled}>
    <Select.Trigger aria-label={label} className={`choice ${className}`}>
      <Select.Value>{options.find(o => o.value === value)?.children ?? value}</Select.Value>
      {suffix && <small className="choice-count">{suffix}</small>}
      <Select.Icon asChild><ChevronDown size={16}/></Select.Icon>
    </Select.Trigger>
    <Select.Portal>
      <Select.Content className="choice-menu" position="popper" sideOffset={4} collisionPadding={10}>
        <Select.ScrollUpButton className="choice-scroll"><ChevronUp size={15}/></Select.ScrollUpButton>
        <Select.Viewport className="choice-list">
          {options.map(o => <Select.Item key={o.value} value={`:${o.value}`} className="choice-item" disabled={o.disabled}>
            <Select.ItemText>{o.children}</Select.ItemText>
            <Select.ItemIndicator><Check size={15}/></Select.ItemIndicator>
          </Select.Item>)}
        </Select.Viewport>
        <Select.ScrollDownButton className="choice-scroll"><ChevronDown size={15}/></Select.ScrollDownButton>
      </Select.Content>
    </Select.Portal>
  </Select.Root>;
}
