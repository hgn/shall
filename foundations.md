# Grundlagen: Anforderungen neu gedacht

Ideensammlung vom 2026-12-25. Die Thesen sind Vorschläge von Claude. Verbindlich ist die
[README.md](README.md) mit den gemeinsam getroffenen Entscheidungen.
Status je These: `vorgeschlagen`, `angenommen`, `überholt`, `verworfen`.

## Ausgangspunkt

Heutige Anforderungssysteme sind um Knappheiten gebaut, die gerade verschwinden:

| Alte Annahme | Folge im Werkzeug | Was sich ändert |
|---|---|---|
| Schreiben und Pflegen ist teuer | Wenige, grobe Anforderungen | Ableiten und Nachziehen kostet fast nichts |
| Code ist teuer | Alles vorab klären | Mehrere Varianten bauen und vergleichen |
| Formalisieren können nur Experten | Prosa mit "shall" | Die KI übersetzt, der Mensch sieht Beispiele |
| Leser füllen Lücken mit Kontext | Lücken bleiben unsichtbar | Agenten füllen sie still und immer wieder anders |

Knapp bleibt das menschliche Urteil: was gewollt ist, was egal ist, wer es entscheiden darf.
Das System soll deshalb möglichst viel Klarheit pro menschlicher Entscheidung gewinnen.

## Kernidee

Eine Anforderung ist kein Satz, sondern eine Entscheidung, die mögliches Verhalten ausschließt.
Die Spezifikation ist die Menge an Verhalten, die danach noch erlaubt ist.

## Thesen

**T1. Urteile sind die Quelle, alles andere ist abgeleitet.** `überholt`
Entschieden ist: Das Requirement selbst gilt, das Warum steht im Log. Ursprüngliche These:
Gespeichert wird, was ein Mensch gesagt oder entschieden hat, unverändert und mit Herkunft.
Regeln, Formeln, Prosa, Tests und Code sind Hypothesen darüber. Sie müssen alle bisherigen
Urteile reproduzieren und dürfen jederzeit von einem besseren Modell neu erzeugt werden.

**T2. Offenheit ist ausdrücklich.** `vorgeschlagen`
Jedes beobachtbare Verhalten ist entschieden, delegiert ("egal, Agent wählt") oder offen.
Ein Agent darf Offenes nicht still schließen. Er meldet es.

**T3. Menschen urteilen über Beispiele, sie schreiben keine Spezifikation.** `vorgeschlagen`
Das System zeigt zwei konkrete Abläufe, die sich unterscheiden, und fragt, welcher richtig ist.
Gefragt wird zuerst, wo Unsicherheit, Schaden und Unumkehrbarkeit am größten sind.

**T4. Jede Entscheidung muss etwas verbieten.** `vorgeschlagen`
Zu ihr gehört mindestens ein erlaubter und ein verbotener Ablauf. Was nichts ausschließt, ist
keine Anforderung.

**T5. Annahmen über die Welt gehören dazu und werden überwacht.** `vorgeschlagen`
Eine Zusage gilt nur unter Annahmen über die Umgebung. Bricht eine Annahme im Betrieb, kommt sie
als neue Frage zurück.

**T6. Entscheidungen haben einen Zweck und können sterben.** `vorgeschlagen`
Fällt der Zweck weg, steht die Entscheidung wieder zur Debatte.

**T7. Jede Zusage trägt ihren Belegstand.** `verworfen`
Belege gehören in andere Systeme, die auf ein Requirement zeigen. Ursprüngliche These:
Behauptet, an Beispielen geprüft, getestet, bewiesen oder im Betrieb beobachtet. Ein Beweis (etwa
mit Rattle) ist die stärkste Stufe gegen die Regel, sagt aber nichts darüber, ob die Regel stimmt.

**T8. Dokumente sind Ansichten.** `vorgeschlagen`
Pflichtenheft, Auditbericht oder Agentenkontext werden für den jeweiligen Leser erzeugt.

## Beispiel

Gesagt: "Der Dienst soll nach einem Absturz neu starten."

    Frage      Der Dienst stürzt beim Start immer sofort ab. Was ist richtig?
               A: Er startet endlos neu.
               B: Er gibt nach einigen Versuchen auf und meldet einen Fehler.
    Urteil     B (Mensch, mit Datum)
    Regel      Nach N Fehlstarts in Folge kein weiterer Versuch, Fehler wird gemeldet. (abgeleitet)
    Offen      Wie groß ist N? Zählt ein Absturz nach drei Tagen Laufzeit mit?
    Delegiert  Wortlaut der Meldung
    Annahme    Jemand oder etwas empfängt die Meldung
    Beleg      an Beispielen geprüft

## Der Mechanismus, der Lücken findet

1. Mehrere Agenten bauen unabhängig aus demselben Stand der Entscheidungen.
2. Die Ergebnisse laufen gegeneinander. Jeder beobachtbare Unterschied ist eine Lücke.
3. Die wichtigste Lücke wird zur Frage, das Urteil kommt in die Quelle, dann von vorn.

Grenze: Wo alle Agenten dieselbe falsche Annahme treffen, entsteht kein Unterschied. Dafür
braucht es zusätzlich gezielte Gegenbeispiele und Rückmeldung aus dem Betrieb.

## Was die Idee zu Fall bringen kann

- **Verallgemeinerung:** Aus wenigen Urteilen folgen viele mögliche Regeln. Wer bestätigt die Regel?
- **Vokabular:** Was überhaupt als beobachtbar gilt, muss jemand festlegen.
- **Weiches:** Für Bedienbarkeit, Geschmack und Ethik fehlt oft ein klares Entweder-oder.
- **Widerspruch:** Menschen urteilen inkonsistent, ändern ihre Meinung und sind sich uneinig.
- **Ermüdung:** Zu viele oder triviale Fragen, und der Mensch klickt nur noch durch.

## Verwandte Arbeiten

Die Bausteine sind nicht neu, die Kombination ist der Versuch: Trennung von Welt und System (Zave
und Jackson), Zielmodelle (KAOS), beispielgeleitete Synthese (CEGIS), testgetriebene Klärung
(TiCoder), Mehrdeutigkeit durch mehrfaches Formalisieren (Kiro), Verhaltenssprache (Allium).
Ein gründlicher Abgleich steht noch aus.

## Erstes Experiment

Eine kleine echte Komponente, von Hand und ohne eigenes Werkzeug: Absicht in wenigen Sätzen,
drei unabhängige Implementierungen, Unterschiede sammeln, fragen, wiederholen.

- **Trägt**, wenn die Unterschiede pro Runde deutlich sinken und die Fragen solche sind, die Hagen
  wirklich selbst entscheiden will.
- **Trägt nicht**, wenn die Fragen trivial bleiben oder die Unterschiede nicht weniger werden.
