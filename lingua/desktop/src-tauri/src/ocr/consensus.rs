// Align independent transcripts to a common reference. Keep spaces and line breaks
// from the reference when the alternatives only disagree about formatting.
struct Alignment {
    symbols: Vec<Option<char>>,
    gaps: Vec<String>,
}

fn align(reference: &[char], candidate: &[char]) -> Option<Alignment> {
    let width = candidate.len() + 1;
    let cells = (reference.len() + 1).checked_mul(width)?;
    if cells > 4_000_000 || reference.len().max(candidate.len()) > u16::MAX as usize - 1 {
        return None;
    }
    let mut costs = vec![0u16; cells];
    for (j, cell) in costs[..width].iter_mut().enumerate() { *cell = j as u16; }
    for (i, a) in reference.iter().enumerate() {
        let row = (i + 1) * width;
        costs[row] = (i + 1) as u16;
        for (j, b) in candidate.iter().enumerate() {
            costs[row + j + 1] = (costs[row - width + j] + u16::from(a != b))
                .min(costs[row + j] + 1).min(costs[row - width + j + 1] + 1);
        }
    }
    let mut output = Alignment {
        symbols: vec![None; reference.len()],
        gaps: vec![String::new(); reference.len() + 1],
    };
    let (mut i, mut j) = (reference.len(), candidate.len());
    while i > 0 || j > 0 {
        let pos = i * width + j;
        if i > 0 && j > 0 && costs[pos] == costs[pos-width-1] + u16::from(reference[i-1] != candidate[j-1]) {
            output.symbols[i-1] = Some(candidate[j-1]);
            i -= 1;
            j -= 1;
        } else if i > 0 && costs[pos] == costs[pos-width] + 1 {
            i -= 1;
        } else {
            output.gaps[i].push(candidate[j-1]);
            j -= 1;
        }
    }
    for gap in &mut output.gaps { *gap = gap.chars().rev().collect(); }
    Some(output)
}

pub(super) fn reconcile(reference: &str, alternatives: &[&str]) -> Option<String> {
    // Two independent supporting engines are needed to override the original.
    if alternatives.len() < 2 { return None; }
    let base: Vec<char> = reference.chars().collect();
    let votes: Vec<_> = alternatives.iter().map(|text| align(&base, &text.chars().collect::<Vec<_>>()))
        .collect::<Option<_>>()?;
    let mut result = String::new();
    for i in 0..=base.len() {
        let first = &votes[0];
        if !first.gaps[i].trim().is_empty() && votes.iter().all(|v| v.gaps[i] == first.gaps[i]) {
            result.push_str(&first.gaps[i]);
        }
        let Some(&original) = base.get(i) else { break };
        let symbol = first.symbols[i];
        if !original.is_whitespace() && votes.iter().all(|v| v.symbols[i] == symbol) {
            if let Some(c) = symbol { result.push(c); }
        } else {
            result.push(original);
        }
    }
    (!result.trim().is_empty() && result != reference).then_some(result)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn identical_independent_alternatives_can_correct_reference() {
        assert_eq!(reconcile("hello world", &["hello, world", "hello, world"]), Some("hello, world".into()));
    }

    #[test]
    fn one_supporting_alternative_is_not_enough() {
        assert_eq!(reconcile("hello world", &["hello, world"]), None);
    }

    #[test]
    fn disagreement_keeps_reference_characters() {
        assert_eq!(reconcile("hello", &["hallo", "hullo"]), None);
    }

    #[test]
    fn whitespace_only_changes_do_not_override_reference() {
        assert_eq!(reconcile("helloworld", &["hello world", "hello world"]), None);
        assert_eq!(reconcile("helloworld", &["hello world", "hello  world"]), None);
    }

    #[test]
    fn huge_alignment_fails_closed() {
        let input = "x".repeat(2_001);
        assert_eq!(reconcile(&input, &[&input, &input]), None);
    }
}
