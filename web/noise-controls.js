import { $, icon } from './ui.js'
import { noiseState, setNoiseEnabled, setNoiseStrength, subscribeNoise } from './noise.js'

const states = {
 off: ['Off', 'Off · Reduce background noise'],
 ready: ['On', 'On · Starts with your microphone'],
 loading: ['Starting…', 'Starting the microphone filter…'],
 active: ['Active', 'Active · Filtering background noise'],
 unavailable: ['Fallback', 'Unavailable · Using standard mic audio']
}

export function noiseControl(place) {
 const settings = place === 'settings'
 return `<button type="button" class="noise-control${settings ? ' choice' : ''}" id="noise-${place}"
  role="switch" aria-label="RNNoise microphone noise suppression" aria-describedby="noise-${place}-status">
  ${icon('audio-lines', settings ? 20 : 17)}
  <span class="noise-copy"><b>RNNoise</b><small id="noise-${place}-status" aria-live="polite"></small></span>
  ${settings ? '<span class="noise-track" aria-hidden="true"></span>' : ''}
 </button>` + (settings ? `
 <div class="noise-options">
   <label for="noise-strength">Suppression strength</label>
   <select id="noise-strength" aria-describedby="noise-strength-hint">
     <option value="standard">Standard</option>
     <option value="strong">Strong</option>
     <option value="maximum">Maximum</option>
   </select>
   <small id="noise-strength-hint">Higher settings quiet the gaps between words. Soft speech may fade. Shared audio stays unchanged.</small>
   <small>For Spotify, choose Share audio only in a call, select the player tab and enable tab audio.</small>
 </div>` : '')
}

function paint(place, {enabled, status, strength}) {
 const button = $('#noise-' + place)
 if (!button) return
 const [short, detail] = states[status]
 button.setAttribute('aria-checked', String(enabled))
 button.setAttribute('data-status', status)
 const setting = $('#noise-strength')
 if (place === 'settings' && setting) {
  setting.value = strength
  setting.disabled = !enabled
 }
 button.title = 'RNNoise · ' + detail + (enabled ? ' · ' + strength : '')
 button.querySelector('small').textContent = place === 'settings' ? detail : short
}

export function wireNoiseControl(place) {
 paint(place, noiseState())
 if (place === 'settings' && $('#noise-strength'))
  $('#noise-strength').onchange = event => setNoiseStrength(event.target.value)
 $('#noise-' + place).onclick = () => setNoiseEnabled(!noiseState().enabled)
}

// Both surfaces rebuild their buttons. Keep one subscription for the page,
// resolving only currently mounted controls when the microphone state changes.
subscribeNoise(state => {
 paint('settings', state)
 paint('call', state)
})
